package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/chromedp"
)

type Result struct {
	StartedAt        time.Time     `json:"started_at"`
	EndedAt          time.Time     `json:"ended_at"`
	DurationSec      float64       `json:"duration_sec"`
	Target           string        `json:"target"`
	ConstantRPS      float64       `json:"constant_rps"`
	Ramp             bool          `json:"ramp"`
	RampStartRPS     float64       `json:"ramp_start_rps"`
	MaxRPS           float64       `json:"max_rps"`
	Method           string        `json:"method"`
	Headers          []string      `json:"headers"`
	UserAgent        string        `json:"user_agent"`
	Concurrency      int           `json:"concurrency"`
	RequestsSent     int64         `json:"requests_sent"`
	ResponsesOK      int64         `json:"responses_ok"`
	Responses4xx     int64         `json:"responses_4xx"`
	Responses5xx     int64         `json:"responses_5xx"`
	BlockedDetected  bool          `json:"blocked_detected"`
	BlockReason      string        `json:"block_reason"`
	BlockAtSecond    *int          `json:"block_at_second,omitempty"`
	BlockAtApproxRPS *float64      `json:"block_at_approx_rps,omitempty"`
	LatencyP50Ms     float64       `json:"latency_p50_ms"`
	LatencyP90Ms     float64       `json:"latency_p90_ms"`
	LatencyP99Ms     float64       `json:"latency_p99_ms"`
	PerSecond        []SecondStats `json:"per_second"`
}

type SecondStats struct {
	SecondIndex    int     `json:"t"`
	PlannedRPS     float64 `json:"planned_rps"`
	Sent           int     `json:"sent"`
	OK             int     `json:"ok"`
	Err4xx         int     `json:"err_4xx"`
	Err5xx         int     `json:"err_5xx"`
	BlockedSignals int     `json:"blocked_signals"`
	AvgLatencyMs   float64 `json:"avg_latency_ms"`
}

type latencyStore struct {
	mu   sync.Mutex
	vals []float64
}

func (ls *latencyStore) add(ms float64) {
	ls.mu.Lock()
	ls.vals = append(ls.vals, ms)
	ls.mu.Unlock()
}

func (ls *latencyStore) quantiles() (p50, p90, p99 float64) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if len(ls.vals) == 0 {
		return 0, 0, 0
	}
	cp := make([]float64, len(ls.vals))
	copy(cp, ls.vals)
	// simple nth_element via sort
	for i := range cp {
		for j := i + 1; j < len(cp); j++ {
			if cp[j] < cp[i] {
				cp[i], cp[j] = cp[j], cp[i]
			}
		}
	}
	n := float64(len(cp))
	idx := func(p float64) int {
		k := int(math.Ceil(p*n)) - 1
		if k < 0 {
			return 0
		}
		if k >= len(cp) {
			return len(cp) - 1
		}
		return k
	}
	p50 = cp[idx(0.50)]
	p90 = cp[idx(0.90)]
	p99 = cp[idx(0.99)]
	return
}

// heuristics for detecting Google blocking responses even when status != 429
func isBlockingStatus(status int) bool {
	return status == 429 || status == 403
}

func bodyLooksBlocked(b []byte) bool {
	s := strings.ToLower(string(b))
	keyPhrases := []string{
		"unusual traffic from your computer network",
		"to continue, please verify that you're not a robot",
		"our systems have detected",
		"solve the captcha",
		"sorry, but your computer or network may be sending automated queries",
	}
	for _, p := range keyPhrases {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func randQuery(wordlist []string) string {
	if len(wordlist) > 0 {
		return wordlist[rand.Intn(len(wordlist))]
	}
	// fallback gibberish
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func replaceQueryPlaceholder(target, q string) string {
	if strings.Contains(target, "{query}") {
		return strings.ReplaceAll(target, "{query}", url.QueryEscape(q))
	}
	u, err := url.Parse(target)
	if err != nil {
		return target
	}
	qv := u.Query()
	// pick a param name if none provided—use "q"
	if _, ok := qv["q"]; ok || strings.Contains(target, "google.") {
		qv.Set("q", q)
	} else if len(qv) == 0 {
		qv.Set("query", q)
	} else {
		// append nonce param
		qv.Set("q", q)
	}
	u.RawQuery = qv.Encode()
	return u.String()
}

func main() {
	var (
		target       string
		maxRPS       float64
		durationStr  string
		ramp         bool
		rampStartRPS float64
		method       string
		headerFlags  multiFlag
		ua           string
		concurrency  int
		timeout      time.Duration
		outPrefix    string
		wordlistPath string
		mode         string
	)

	flag.StringVar(&target, "target", "", "Target URL. Use {query} placeholder, e.g., https://www.google.com/search?q={query}")
	flag.Float64Var(&maxRPS, "max-rps", 20, "Maximum requests per second")
	flag.StringVar(&durationStr, "duration", "60s", "Test duration (e.g., 60s, 2m)")
	flag.BoolVar(&ramp, "ramp", true, "Ramp up from ramp-start-rps to max-rps over duration")
	flag.Float64Var(&rampStartRPS, "ramp-start-rps", 1, "Starting RPS for ramp mode")
	flag.StringVar(&method, "method", "GET", "HTTP method (GET/POST)")
	flag.Var(&headerFlags, "header", "Extra header (repeatable), e.g., -header 'Accept-Language: en-US'")
	flag.StringVar(&ua, "user-agent", "ratecheck/0.1 (+https://github.com/your-org/ratecheck)", "User-Agent header")
	flag.IntVar(&concurrency, "concurrency", 50, "Max concurrent workers")
	flag.DurationVar(&timeout, "timeout", 8*time.Second, "Per-request timeout")
	flag.StringVar(&outPrefix, "out", "ratecheck", "Output file prefix (JSON/CSV)")
	flag.StringVar(&wordlistPath, "wordlist", "", "Optional path to a wordlist file for {query} values")
	flag.StringVar(&mode, "mode", "http", "Request mode: http | headless") // <-- NEW FLAG

	flag.Parse()

	if target == "" {
		log.Fatal("missing --target")
	}
	dur, err := time.ParseDuration(durationStr)
	if err != nil {
		log.Fatalf("invalid --duration: %v", err)
	}
	if maxRPS <= 0 {
		log.Fatal("--max-rps must be > 0")
	}
	if ramp && rampStartRPS <= 0 {
		log.Fatal("--ramp-start-rps must be > 0")
	}

	// Load wordlist if provided
	var words []string
	if wordlistPath != "" {
		f, err := os.Open(wordlistPath)
		if err != nil {
			log.Fatalf("failed to open wordlist: %v", err)
		}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			w := strings.TrimSpace(sc.Text())
			if w != "" {
				words = append(words, w)
			}
		}
		_ = f.Close()
	}

	// HTTP client tuned for high QPS
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          1000,
		MaxIdleConnsPerHost:   1000,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableCompression:    false,
	}
	client := &http.Client{Transport: tr, Timeout: timeout}

	start := time.Now()
	end := start.Add(dur)

	var (
		reqSent   int64
		resOK     int64
		res4xx    int64
		res5xx    int64
		blockOnce atomic.Bool
		blockAt   atomic.Int64 // second index
		blockWhy  atomic.Value // string
	)
	latStore := &latencyStore{}

	// Per-second buckets
	seconds := int(math.Ceil(dur.Seconds()))
	perSec := make([]*SecondStats, seconds)
	for i := 0; i < seconds; i++ {
		perSec[i] = &SecondStats{SecondIndex: i}
	}

	// worker semaphore
	sem := make(chan struct{}, concurrency)

	// function to compute planned rps at time t
	plannedRPSAt := func(t time.Time) float64 {
		elapsed := t.Sub(start).Seconds()
		total := dur.Seconds()
		if !ramp || total == 0 {
			return maxRPS
		}
		if elapsed < 0 {
			elapsed = 0
		}
		if elapsed > total {
			elapsed = total
		}
		return rampStartRPS + (maxRPS-rampStartRPS)*(elapsed/total)
	}

	ctx, cancel := context.WithDeadline(context.Background(), end)
	defer cancel()

	// dispatcher loop, ticks per second
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	// === HEADLESS REQUEST FUNCTION ===
	runHeadlessRequest := func(urlStr string) (status string, blocked bool, err error) {
		hctx, cancel := chromedp.NewContext(ctx)
		defer cancel()

		var html string
		err = chromedp.Run(hctx,
			chromedp.Navigate(urlStr),
			chromedp.WaitReady("body", chromedp.ByQuery),
			chromedp.InnerHTML("html", &html, chromedp.ByQuery),
		)
		if err != nil {
			return "navigation_error", false, err
		}
		blocked = bodyLooksBlocked([]byte(html))
		return "ok", blocked, nil
	}

	dispatch := func(secIdx int, rps float64) {
		n := int(math.Round(rps))
		if n < 1 {
			n = 1
		}
		perSec[secIdx].PlannedRPS = rps
		perSec[secIdx].Sent = n
		for i := 0; i < n; i++ {
			sem <- struct{}{}
			atomic.AddInt64(&reqSent, 1)
			go func(sec int) {
				defer func() { <-sem }()
				q := randQuery(words)
				urlStr := replaceQueryPlaceholder(target, q)

				t0 := time.Now()
				if mode == "headless" {
					_, blocked, err := runHeadlessRequest(urlStr)
					latMs := time.Since(t0).Seconds() * 1000
					latStore.add(latMs)
					if err != nil {
						perSec[sec].Err5xx++
						atomic.AddInt64(&res5xx, 1)
						return
					}
					atomic.AddInt64(&resOK, 1)
					perSec[sec].OK++
					if blocked {
						perSec[sec].BlockedSignals++
						if !blockOnce.Load() {
							blockOnce.Store(true)
							blockAt.Store(int64(sec))
							blockWhy.Store("body_phrase_detected")
						}
					}
					return
				}

				// HTTP mode (existing logic)
				req, _ := http.NewRequest(method, urlStr, nil)
				req = req.WithContext(ctx)
				req.Header.Set("User-Agent", ua)
				for _, h := range headerFlags {
					kv := strings.SplitN(h, ":", 2)
					if len(kv) == 2 {
						req.Header.Set(strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1]))
					}
				}
				resp, err := client.Do(req)
				latMs := time.Since(t0).Seconds() * 1000
				latStore.add(latMs)
				if err != nil {
					perSec[sec].Err5xx++
					atomic.AddInt64(&res5xx, 1)
					return
				}
				defer resp.Body.Close()

				limited := io.LimitReader(resp.Body, 8192)
				body, _ := io.ReadAll(limited)

				status := resp.StatusCode
				if status >= 200 && status < 300 {
					atomic.AddInt64(&resOK, 1)
					perSec[sec].OK++
				} else if status >= 400 && status < 500 {
					atomic.AddInt64(&res4xx, 1)
					perSec[sec].Err4xx++
				} else if status >= 500 {
					atomic.AddInt64(&res5xx, 1)
					perSec[sec].Err5xx++
				}

				if isBlockingStatus(status) || bodyLooksBlocked(body) {
					perSec[sec].BlockedSignals++
					if !blockOnce.Load() {
						blockOnce.Store(true)
						blockAt.Store(int64(sec))
						if isBlockingStatus(status) {
							blockWhy.Store(fmt.Sprintf("status_%d", status))
						} else {
							blockWhy.Store("body_phrase_detected")
						}
					}
				}
			}(secIdx)
		}
	}

	secIdx := 0
	for now := range ticker.C {
		if now.After(end) {
			break
		}
		rps := plannedRPSAt(now)
		if secIdx < len(perSec) {
			dispatch(secIdx, rps)
		}
		secIdx++
		select {
		case <-ctx.Done():
			break
		default:
		}
	}

	for i := 0; i < cap(sem); i++ {
		sem <- struct{}{}
	}

	p50, p90, p99 := latStore.quantiles()
	res := Result{
		StartedAt:    start,
		EndedAt:      time.Now(),
		DurationSec:  dur.Seconds(),
		Target:       target,
		ConstantRPS:  maxRPS,
		Ramp:         ramp,
		RampStartRPS: rampStartRPS,
		MaxRPS:       maxRPS,
		Method:       method,
		Headers:      headerFlags,
		UserAgent:    ua,
		Concurrency:  concurrency,
		RequestsSent: reqSent,
		ResponsesOK:  resOK,
		Responses4xx: res4xx,
		Responses5xx: res5xx,
		LatencyP50Ms: p50,
		LatencyP90Ms: p90,
		LatencyP99Ms: p99,
	}

	// finalize per-second stats and estimate block threshold
	res.PerSecond = make([]SecondStats, 0, len(perSec))
	var blockAtRPS *float64
	var blockAtSecond *int
	if blockOnce.Load() {
		sec := int(blockAt.Load())
		if sec >= 0 && sec < len(perSec) {
			rps := perSec[sec].PlannedRPS
			blockAtRPS = &rps
			blockAtSecond = &sec
		}
		res.BlockedDetected = true
		res.BlockAtApproxRPS = blockAtRPS
		res.BlockAtSecond = blockAtSecond
		if v := blockWhy.Load(); v != nil {
			res.BlockReason = v.(string)
		}
	}

	// write JSON
	jsonPath := outPrefix + ".json"
	fj, err := os.Create(jsonPath)
	if err == nil {
		enc := json.NewEncoder(fj)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		_ = fj.Close()
	}

	// write CSV per-second
	csvPath := outPrefix + "_per_second.csv"
	fc, err := os.Create(csvPath)
	if err == nil {
		fmt.Fprintln(fc, "second,planned_rps,sent,ok,err_4xx,err_5xx,blocked_signals,avg_latency_ms")
		for _, s := range perSec {
			fmt.Fprintf(fc, "%d,%.2f,%d,%d,%d,%d,%d,%.2f\n",
				s.SecondIndex, s.PlannedRPS, s.Sent, s.OK, s.Err4xx, s.Err5xx, s.BlockedSignals, s.AvgLatencyMs)
		}
		_ = fc.Close()
	}

	// human summary
	fmt.Println("=== ratecheck summary ===")
	fmt.Printf("Target:        %s\n", target)
	fmt.Printf("Duration:      %s\n", dur)
	if ramp {
		fmt.Printf("Ramp:          yes (%.1f -> %.1f rps)\n", rampStartRPS, maxRPS)
	} else {
		fmt.Printf("Ramp:          no (constant %.1f rps)\n", maxRPS)
	}
	fmt.Printf("Concurrency:   %d\n", concurrency)
	fmt.Printf("Requests sent: %d\n", reqSent)
	fmt.Printf("2xx: %d | 4xx: %d | 5xx: %d\n", resOK, res4xx, res5xx)
	fmt.Printf("Latency p50/p90/p99: %.1f / %.1f / %.1f ms\n", p50, p90, p99)
	if res.BlockedDetected {
		fmt.Printf("BLOCK DETECTED at ~%.1f rps (t=%ds), reason=%s\n",
			*res.BlockAtApproxRPS, *res.BlockAtSecond, res.BlockReason)
	} else {
		fmt.Println("No blocking detected.")
	}
	fmt.Printf("Outputs: %s, %s\n", jsonPath, csvPath)
}

// multiFlag allows repeated -header flags
type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ", ")
}

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}
