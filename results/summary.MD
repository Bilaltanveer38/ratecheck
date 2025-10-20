## 1. Baseline test (gentle start)

### Ramp from 1 → 10 rps over 60 seconds.

`
./ratecheck \
--target "https://www.google.com/search?q={query}" \
--max-rps 10 \
--duration 60s \
--ramp=true \
--ramp-start-rps 1 \
--concurrency 30 \
--wordlist words.txt
`

Results:
```
=== ratecheck summary ===
Target:        https://www.google.com/search?q={query}
Duration:      1m0s
Ramp:          yes (1.0 -> 10.0 rps)
Concurrency:   30
Requests sent: 326
2xx: 325 | 4xx: 0 | 5xx: 1
Latency p50/p90/p99: 949.5 / 981.9 / 2231.1 ms
No blocking detected.
Outputs: ratecheck.json, ratecheck_per_second.csv
```


## 2. Mid-range test

### Ramp 1 → 30 rps over 90 seconds.

`
./ratecheck \
  --target "https://www.google.com/search?q={query}" \
  --max-rps 30 \
  --duration 90s \
  --ramp=true \
  --ramp-start-rps 1 \
  --concurrency 80 \
  --wordlist words.txt`

Results:
```
=== ratecheck summary ===
Target:        https://www.google.com/search?q={query}
Duration:      1m30s
Ramp:          yes (1.0 -> 30.0 rps)
Concurrency:   80
Requests sent: 1380
2xx: 779 | 4xx: 578 | 5xx: 23
Latency p50/p90/p99: 1024.8 / 1339.7 / 2298.0 ms
BLOCK DETECTED at ~22.3 rps (t=65s), reason=status_429
Outputs: ratecheck.json, ratecheck_per_second.csv

```

## 3. High-stress test (constant load)

### Hold 50 rps for 60 seconds (no ramp).

`bilaltanveer@Bilals-MacBook-Pro ratecheck % ./ratecheck \
  --target "https://www.google.com/search?q={query}" \
  --max-rps 50 \
  --duration 60s \
  --ramp=false \
  --concurrency 100 \
  --wordlist words.txt
`

```
=== ratecheck summary ===
Target:        https://www.google.com/search?q={query}
Duration:      1m0s
Ramp:          no (constant 50.0 rps)
Concurrency:   100
Requests sent: 2950
2xx: 1 | 4xx: 2909 | 5xx: 40
Latency p50/p90/p99: 1137.2 / 1687.2 / 2178.4 ms
BLOCK DETECTED at ~50.0 rps (t=0s), reason=status_429
Outputs: ratecheck.json, ratecheck_per_second.csv

```