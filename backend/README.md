# backend

Go module (Go 1.25.0 + `toolchain go1.26.12`, go-zero / goctl v1.11.0 — ADR-0018).

```
backend/
  console-api/    control-plane API (/console/api): 59-endpoint .api contract + goctl skeletons + API.md
  gateway/        data-plane /v1 API gateway (stateless rest.Server, port 8080)
  ops-api/        internal ops API (/ops/api): 22-endpoint .api contract + goctl skeletons + API.md
  usage/          G4 metering consumer + daily jobs deployable (no public ingress; /healthz,/readyz)
  cmd/
    errorcatalog/ regenerate/verify the error catalog from docs/api/v1-contract.md §5.2
    fakerouter/   thin binary exposing internal/testutil/fakerouter scenarios
    migrate/      migrate / seed-catalog / partition subcommands (schema migrations live in migrations/)
  internal/
    apperror/     platform error type + unified JSON envelope + go-zero httpx handler
    audit/        audit writer: action whitelist, email masking, same-tx tenant/ops/dual write
    catalog/      configs/models.yaml loader + one-shot seed (writes ops_audit_events actor=system)
    contract/     golden fixture loader + .api-vs-docs endpoint parity tests (IMP-04)
    clientinfo/   client IP (X-Forwarded-For leftmost valid / RemoteAddr) + UA truncation to 512 bytes
    clock/        Clock interface + System/Fake clocks for non-hot-path logic
    dbtest/       TEST_DATABASE_URL / TEST_REDIS_ADDR defaults + temp-database helpers for integration tests
    errorcatalog/ generated v1 error catalog (code -> 中文说明/建议动作/是否可重试) + Lookup/All
    estimator/    local tiktoken BPE tokenizer (OpenAI families) + bytes/4 fallback, usage_note constants, Reserve formula
    httpmw/       CSRF double-check, JSON-only content type, security headers, request-ID middleware
    metrics/      Prometheus business metrics registry (gateway/router/metering/console/infra, IMP-17)
    obslog/       unified logx JSON fields, one-per-request summary log + scrubbing writer (IMP-17)
    otelx/        OpenTelemetry tracing (W3C traceparent, ParentBased(TraceIDRatio), otlpgrpc, spans, IMP-17)
    ids/          injectable prefixed-ULID generator (Real / deterministic NewSequence)
    metering/     metering Event/UsageEvent/CallRecord shape, Redis enqueuer, fallback chain
                  (XADD→PG→spool→replay), transactional PG writer, upstream_error sanitization,
                  interrupted-usage rules, usage_aggregates query helper
    pagination/   cursor pagination (limit default 50 max 100, opaque base64url cursor, Page{items,next_cursor})
    partition/    monthly partition maintenance (ensure upcoming, drop expired) for metering/audit tables
    ptcalc/       pure pt discount/list-cost/reservation rounding rule (integer micro-units)
    ptcost/       per-request pt cost module: price version by event time + pt 倍率 snapshot
                  → ReservePT / ActualPT / Ledger (gateway reservation, release and usage_costs agree)
    redact/       redact.Scrub / Sensitive / ScrubMap / ScrubHeader (T-OBS-01)
    sessionstore/ shared opaque session store (Redis hot path + PG authoritative), cookie/CSRF
                  helpers, cookie jar and login failure counter for both identities (console
                  and ops keep their own tables, cookie names and Redis prefixes — ADR-0020)
    reqid/        request_id (`req_` + ULID) context/header helpers
    sqllike/      literal `%q%` ILIKE patterns (escapes `\`, `%`, `_`) for list `q` search
    tenant/       tenant-scoped repository base (Scope + Scoped handle; org_id/project_id injected)
    testutil/fakerouter/  shared fake Router scenarios (single source of truth)
    token/        API key (`sk-` + 43 base62) + token generation and SHA-256 hashing
  migrations/     embedded golang-migrate SQL migrations (up-only, forward compatible)
  testdata/golden/   byte-level contract fixtures: v1/ (SSE, error envelope, 429 headers,
                     /v1/models), console/ and ops/ (error envelopes, session, pagination, ...)
  docker-compose.test.yml   PostgreSQL 17 + Redis 7 for integration runs
```

Commands (from the repo root):

```sh
make test              # go test -race ./... (expects the test stack; see make test-integration)
make test-integration  # start PG+Redis, migrate, run tests, tear down
make migrate           # apply migrations to the Compose test stack
make build
make helm-lint         # helm lint/template the chart for staging and prod
make lint              # gofmt + go vet + goctl api validate + web lint
```

`go test ./...` includes `backend/deploy` (`deploy_test.go`), which shells out
to `helm lint`/`helm template` for `deploy/helm/sass-platform`; install Helm
v4.3.3 locally (CI uses `azure/setup-helm@v4`) or run the package tests
selectively. `make test` does not run the coverage gate (`make coverage-gate` runs
`scripts/ci/check-coverage.sh`, whose package list lives in
`scripts/ci/coverage-packages.txt`) — see `docs/operations/testing-strategy.md` §5;
CI runs the same steps plus coverage.

`cmd/migrate` subcommands (DSN from `-dsn`, `DATABASE_URL`, or `TEST_DATABASE_URL`):

```sh
cd backend
go run ./cmd/migrate migrate                              # apply all pending migrations (idempotent)
go run ./cmd/migrate seed-catalog -f ../configs/models.yaml   # import the initial catalog
go run ./cmd/migrate partition                            # ensure next month, drop expired partitions
```

Schema notes for later tickets:

- 22 tables; tenant tables carry `org_id` (ADR-0001). Project-level tables (`api_keys`, `quotas`)
  use the composite FK `(org_id, project_id) -> projects(org_id, id)`.
- `usage_events`, `call_records`, `usage_aggregates`, `audit_events`, `ops_audit_events` are
  monthly `RANGE` partitioned by time. Partitions are provisioned by the migration for the current
  and next month and thereafter by the `partition` job; a write outside every partition fails
  loudly (never auto-created).
- Append-only: `usage_events`, `call_records`, `audit_events`, `ops_audit_events` deny
  UPDATE/DELETE/TRUNCATE to the application role `sass_app` and carry a `BEFORE UPDATE OR DELETE`
  trigger that raises `append-only table` (cloned onto every partition), plus a `BEFORE TRUNCATE`
  guard on the parent. `usage_aggregates` stays read/write for incremental upserts and daily
  rebuilds.
- Idempotency: a partitioned table cannot have a global `UNIQUE(request_id)`, so the consumer's
  `INSERT ... ON CONFLICT (request_id) DO NOTHING` claims the id in the small unpartitioned
  registry tables `usage_event_keys` / `call_record_keys` (see `docs/data/metering-model.md` §5);
  the detail tables are keyed by `(request_id, <time column>)`. The same applies to
  `(event_id, created_at)` on the audit tables.
- Database roles: `sass_app` is the NOLOGIN application role with the restricted grants above;
  services connect with a login role that is a member of `sass_app` (in local/test the Compose
  user `sass` is granted `sass_app`, so `SET LOCAL ROLE sass_app` works in tests). Migrations and
  the `partition` job must run as the schema owner / migration role (it needs `CREATE TABLE` and
  `DROP TABLE` on the partitioned parents). The `btree_gist` extension is required for the price
  interval exclusion constraint.
- Test helpers that need an isolated database use `dbtest.TempDB(t)` (creates a throwaway database
  on the Compose PostgreSQL instance, migrates it, drops it afterwards); `dbtest.NewTempDB(t)` opens
  an empty throwaway database when a test exercises the migration itself. Each test pool is capped
  at 8 connections (`maxOpenConns`); `sass_tmp_*` databases left behind by killed test runs older
  than 30 minutes are dropped on the next `NewTempDB` call, and `make compose-clean` clears
  leftovers on demand.
- Test Redis clients come from `dbtest.Redis(t)` / `dbtest.RedisAt(t, addr)` /
  `dbtest.RedisFromConf(t, conf)` — never a bare `redis.MustNewRedis`, whose connect-time ping
  uses a 1s timeout that flakes when many test binaries share the test Redis
  (`internal/dbtest/guard_test.go` enforces this). Tests namespace their keys/streams per test and
  never call `FLUSHDB`. Locally, `go test -race -p 2 ./...` keeps the shared stack comfortable.

Regenerate the v1 error catalog after editing the error table in `docs/api/v1-contract.md` §5.2 (one command writes both the Go package data and the web console JSON consumed by `/docs` and the call-record detail):

```sh
cd backend
go run ./cmd/errorcatalog -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go -json-out ../web/src/lib/error-catalog.json
go run ./cmd/errorcatalog -check -in ../docs/api/v1-contract.md -out internal/errorcatalog/catalog_gen.go -json-out ../web/src/lib/error-catalog.json
```

Shared-library conventions (IMP-03):

- `apperror.Handler` is registered once at startup with `httpx.SetErrorHandlerCtx(apperror.Handler)`; middleware that runs outside httpx uses `apperror.Write(w, r, err)`.
- `httpmw.RequestID` generates `req_` + ULID before auth, stores it in the context and sets `x-request-id` on every response; `httpmw.CSRFConfig` enforces the `X-CSRF-Token` + Origin/Referer double check on writes (exempt login / accept-invite / reset-password / client-errors via `Exempt`).
- Config: `json:",default=value"` / `conf.UseEnv()`; time comes from `clock.Clock`, IDs from `ids.Generator` (`reqid.New` is injectable for deterministic tests).
- `audit.NewWriter(db)` writes tenant (`audit_events`), ops (`ops_audit_events`) or dual-write events; pass the business transaction via `WriteTenantTx`/`WriteOpsTx`/`WriteTenantAndOpsTx` so a failed audit insert rolls the change back.

Contract workflow (IMP-04):

- `console-api/console-api.api` (59 endpoints) and `ops-api/ops-api.api` (22 endpoints) are the
  route/type contracts; `backend/internal/contract` checks they match
  `docs/api/console-api.md` §2 and `docs/architecture/ops-console.md` §4.2 one-to-one, and
  loads the golden fixtures under `backend/testdata/golden/`. Contract changes update the
  doc, the `.api`, and the fixture first.
- Regenerate after editing a `.api` contract (run from the repo root; goctl preserves existing
  handler/logic files):

```sh
goctl api validate -api backend/console-api/console-api.api
goctl api go -api backend/console-api/console-api.api -dir backend/console-api --style go_zero
goctl api validate -api backend/ops-api/ops-api.api
goctl api go -api backend/ops-api/ops-api.api -dir backend/ops-api --style go_zero
```

- The `.api` files declare `CSRFMiddleware` but its real implementation lives
  in `internal/httpmw` (wired in `svc/service_context.go`); goctl scaffolds an
  unused `internal/middleware/csrf_middleware.go` stub in both services on
  every regeneration. Delete that untracked stub (`git status` / `git clean`
  it) — never wire or keep it.
