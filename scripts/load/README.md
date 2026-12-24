# Load & soak scenarios

Manual / pre-release scripts for the local Compose stack. **Not part of PR CI**
(docs/operations/testing-strategy.md §4); results are recorded in the release
checklist (IMP-19).

## Scenario matrix

| # | Scenario | Traffic | Checks |
|---|----------|---------|--------|
| 1 | Gateway concurrency | `POST /v1/chat/completions` with N virtual users | p95/p99 latency, error rate, concurrency lease accounting |
| 2 | Rate-limit 429 behaviour | sustained requests above project RPM/TPM | 429 with `rate_limit_exceeded` + `x-ratelimit-*` + `Retry-After`, no 5xx |
| 3 | Streaming TTFT / latency baseline | `stream: true` mixed with non-streaming | TTFT p95, stream completion rate, no truncated streams |
| 4 | Metering drain | traffic burst then idle | `metering:events` lag returns to 0, PG row counts match |

## Running

Use k6 (preferred, `brew install k6`) against `deploy/docker-compose.local.yml`
with `cmd/fakerouter` as the upstream Router:

```sh
k6 run -e BASE_URL=http://localhost:8080 -e API_KEY=sk-... scripts/load/gateway-concurrency.js
```

The scripts are skeletons: thresholds are intentionally absent while there is
no stable baseline (testing-strategy §4); record observed numbers in the
release checklist instead.
