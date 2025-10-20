# ratecheck

A tiny CLI to probe rate limits and blocking behavior of Google Search.

## Install

```bash
git clone https://github.com/your-org/ratecheck
cd ratecheck
go build ./cmd/ratecheck
./ratecheck --help
```

## Quick start

Google example (uses `{query}` placeholder):

```bash
./ratecheck   --target "https://www.google.com/search?q={query}"   --max-rps 30   --duration 90s   --concurrency 100
```

Constant load (no ramp):

```bash
./ratecheck   --target "https://example.com/api?q={query}"   --max-rps 50   --duration 60s   --ramp=false
```

You can add headers (repeatable):

```bash
./ratecheck   --target "https://www.google.com/search?q={query}"   --max-rps 10 --duration 30s   --header "Accept-Language: en-US,en;q=0.9"
```

## How it works

- Generates random query values from a wordlist (optional) or random bytes.
- Supports **linear ramp** from `--ramp-start-rps` to `--max-rps` across the test duration, or constant load.
- Tracks per‑second send counts, HTTP statuses, and simple latency percentiles.
- Detects likely **blocking** via:
  - HTTP **429** or **403**
  - Body phrases commonly returned by protective systems (e.g., “unusual traffic” / captcha prompts).
- Emits a machine‑readable summary (`ratecheck.json`) and per‑second CSV (`ratecheck_per_second.csv`).

## Output

- `ratecheck.json` — overall metrics and first block estimate
- `ratecheck_per_second.csv` — per‑second counts useful for graphs

