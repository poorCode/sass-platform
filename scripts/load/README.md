# Load & soak scenarios

Manual / pre-release scripts for the local Compose stack. **Not part of PR CI**
(docs/operations/testing-strategy.md §4); results are recorded in the release
checklist (IMP-19).

## Scenario matrix

| # | Scenario | Traffic | Checks |
|---|----------|---------|--------|
| 1 | Gateway concurrency | `POST /v1/chat/completions` with N virtual users | p95/p99 latency, error rate, concurrency lease accounting |
| 2 | Rate-limit 429 behaviour | sustained requests above project RPM/TPM | 429 with `rate_limit_exceeded` + `x-ratelimit-*` + `Retry-After`, no 5xx |
| 3 | Streaming latency baseline | `stream: true` mixed with non-streaming | full-stream duration p95 (`stream_duration_ms`; true TTFT needs a streaming k6 client, wired in IMP-19), stream completion rate, no truncated streams |

## Running

Use k6 (preferred, `brew install k6`) against the local stack: start PG/Redis
with `docker compose -f backend/docker-compose.test.yml up -d --wait`, then run
the Go services with `go run` (gateway on :8080, `cmd/fakerouter` as the
upstream Router) and `web` with `pnpm dev` — see `docs/operations/deployment.md`
§1 and `backend/README.md`:

```sh
k6 run -e BASE_URL=http://localhost:8080 -e API_KEY=sk-... scripts/load/gateway-concurrency.js
```

The scripts are skeletons: thresholds are intentionally absent while there is
no stable baseline (testing-strategy §4); record observed numbers in the
release checklist instead.

Results go in `docs/operations/launch-drill-report.md` §a (load test template +
record table; status pending human until run against staging), and the
acceptance checklist status lives in
`docs/operations/deployment-checklist-archive.md`.
