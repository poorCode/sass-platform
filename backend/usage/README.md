# usage

G4 metering deployment unit (IMP-12, `docs/architecture/data-plane-gateway.md`
§6, ADR-0011, `docs/data/metering-model.md`). It has **no public ingress**
(`docs/operations/deployment.md` §2.1): its only HTTP routes are the liveness
and readiness probes; go-zero `DevServer` exposes `/metrics` on the internal
metrics port.

It does two things:

1. **Metering consumer** — a Redis Streams consumer group on
   `metering:events` turning gateway events into the append-only `usage_events`
   and `call_records` detail tables plus incremental `usage_aggregates`
   (hour + day UTC buckets).
2. **Daily scheduled jobs** — aggregate rebuild, monthly-quota reconciliation,
   retention cleanup, and the catalog/Router health probe.

The gateway producer side livens in `backend/internal/metering` and
`backend/gateway` (fallback chain XADD → direct PG → disk spool → replay);
this service owns the consumer and jobs.

## Consumer

- Consumer group `usage` on `metering:events` (created at stream start with
  `XGROUP CREATE ... 0 MKSTREAM`, idempotent; events produced before the first
  consumer starts are still consumed).
- Blocking reads use a dedicated connection node (`redis.CreateBlockingNode`)
  so `XREADGROUP BLOCK` never exhausts the regular pool.
- Batch `XREADGROUP` (`Consumer.BatchSize`) → **one transaction per batch**:
  claim `request_id` in `usage_event_keys` / `call_record_keys`
  (`INSERT ... ON CONFLICT (request_id) DO NOTHING`) → only when the claim
  inserted: insert `usage_events` + `call_records` and increment
  `usage_aggregates` (hour and day UTC buckets) → `XACK` after commit.
- `XAUTOCLAIM` (every `Consumer.ClaimInterval`, idle ≥ `Consumer.ClaimMinIdle`)
  reclaims messages left pending by a crashed consumer. A message whose
  pending delivery count exceeds `Consumer.MaxRetries` is moved to the
  dead-letter stream `metering:dead` (with `original_id` + `reason`) and
  `XACK`ed; alerts are emitted via the Observer (structured log).
- Duplicate deliveries are counted (`duplicate` signal); the **same
  `request_id` with a different payload keeps the first payload** and raises a
  `payload_mismatch` alert.
- Malformed messages are left pending (never block valid ones) and are
  dead-lettered after `Consumer.MaxRetries` reclaims.

## Daily jobs (`internal/jobs`)

`RunDaily` runs under a PostgreSQL advisory lock (`pg_try_advisory_lock`) so
multiple replicas are safe: a replica that cannot take the lock returns
`Skipped: true` and does nothing. `Run` triggers it immediately at startup and
then every `Jobs.Interval` (default 24h). Tests call `RunDaily` directly with
an injected clock (`internal/clock`).

1. **Partition upkeep** — ensure the current and next month partitions of
   `usage_events`, `call_records` and `usage_aggregates` exist
   (`internal/partition`). Audit tables are left to the platform partition job.
2. **Aggregate rebuild** (`internal/rebuild`) — for yesterday and every day in
   `Jobs.LookbackDays` (default 7) recompute the `day`-granularity
   `usage_aggregates` rows from `usage_events` and replace them in one
   transaction (delete day bucket + insert recomputed rows). Today's bucket is
   never rebuilt (it is still being incrementally aggregated); hour buckets
   are untouched.
3. **Monthly quota reconciliation** — `ratelimit.ReconcileMonthlyQuota`
   (IMP-09, T-QL-09): recompute the UTC month's `total_tokens` per project
   from `usage_events`, compare with Redis `quota:month:<project_id>:<yyyymm>`,
   correct differences (restoring the end-of-month+7d TTL) and alert
   (`reconcile_diff`). Immediately after it, **personal quota reconciliation**
   (`ratelimit.ReconcilePersonalQuota`, T-PQ-05) sums the month's
   `usage_costs.pt_micro` per `(org_id, user_id)` (project-key rows with NULL
   user are ignored), corrects Redis `quota:personal:<org_id>:<user_id>:<yyyymm>`
   and emits a `reconcile_diff` signal carrying `OrgID`/`UserID`, the pt diff
   and ratio; the report is `DailyReport.PersonalReconcile`.
4. **Retention cleanup** (`internal/retention`, T-MT-07, T-AUD-12, T-AUD-13):
   - `call_records` 90 days, `usage_events` and `usage_aggregates` 24 months
     — whole-month partition `DROP` via `partition.DropExpiredTables` (from
     bucket end) with dedup registry pruning; dropped ranges are logged;
   - `sessions` / `ops_sessions` expired or revoked + 30 days;
   - `password_reset_tokens` expired or used + 7 days;
   - `invitations` terminal (accepted/revoked/expired) + 90 days;
   - `users` soft-deleted + 30 days (hard delete, cascades their sessions).
   - Audit tables (`audit_events`, `ops_audit_events`) are **never touched**.
   - Metering facts are **never deleted when a tenant is deleted** (ADR-0002).
5. **Catalog/Router probe** (`internal/probe`, T-CAT-04) — enabled when
   `Jobs.ProbeEndpoints` is non-empty. For every `active` model send a minimal
   Router request (chat: `POST /v1/chat/completions` with
   `max_completion_tokens: 1`; embeddings: `POST /v1/embeddings` with a tiny
   input, both using `router_model_id` and the internal service token); a
   non-2xx or transport error is a mismatch → alert + operational log. Never
   runs on the request path; the catalog stays the public source of truth.

## Other packages

- `internal/cost` — cost helper (T-MT-09): matches the event time against
  `ModelPrice` half-open intervals `[effective_from, effective_to)` and returns
  integer micro-units
  (`input_tokens/1e6 × input_price + output_tokens/1e6 × output_price +
  cache_read_tokens/1e6 × cache_read_price`, half-up rounding, no floats).
  `UsageEvent` carries no money column.
- `internal/server` — `Process` built from `usage.go` (main): `/healthz`,
  `/readyz` (PG + Redis reachable → 503 otherwise), `StartBackground`/`Stop`.

## Configuration

`etc/usage.yaml` (environment variables expanded with `conf.UseEnv()`):

| Key | Default | Meaning |
|---|---|---|
| `Port` | `8083` | internal HTTP port (`/healthz`, `/readyz` only) |
| `DatabaseURL` | `${DATABASE_URL}` | PostgreSQL DSN |
| `Redis.Host` | `${REDIS_ADDR}` | shared Redis (metering stream + quota counters) |
| `Consumer.Stream` | `metering:events` | metering Redis Stream |
| `Consumer.DeadLetter` | `metering:dead` | dead-letter stream (after `MaxRetries`) |
| `Consumer.Group` | `usage` | consumer group name |
| `Consumer.ConsumerName` | `usage-1` | replica identity (unique per replica) |
| `Consumer.BatchSize` | `100` | `XREADGROUP` / `XAUTOCLAIM` batch size |
| `Consumer.MaxRetries` | `5` | deliveries before dead-lettering |
| `Consumer.ClaimMinIdle` | `60s` | idle time before `XAUTOCLAIM` reclaims |
| `Consumer.ClaimInterval` | `30s` | `XAUTOCLAIM` cadence |
| `Consumer.Block` | `5s` | `XREADGROUP BLOCK` wait |
| `Jobs.Interval` | `24h` | daily job cadence |
| `Jobs.LookbackDays` | `7` | days rebuilt by the aggregate rebuild |
| `Jobs.ProbeEndpoints` | `${ROUTER_ENDPOINTS}` | Router list for the daily probe (empty disables it) |
| `Jobs.ProbeToken` | `${X_PLATFORM_SERVICE_TOKEN}` | internal Router credential |
| `Jobs.ProbeTokenHeader` | `X-Platform-Service-Token` | header carrying the credential |
| `Jobs.ProbeTimeout` | `10s` | per-probe HTTP timeout |
| `DevServer.Port` / `EnableMetrics` / `EnablePprof` | `6060` / `true` / `false` | Prometheus metrics on the internal port |

### DB role note

The application role `sass_app` has `INSERT`/`SELECT` on `usage_events`,
`call_records`, `usage_event_keys` and `call_record_keys` (append-only), and
read/write on `usage_aggregates`. Retention partition `DROP` (and `CREATE`)
needs DDL privileges, i.e. the migration/owner role.

- If the usage Pod connects with a DDL-capable role (tests run as the
  migration/superuser `sass` role), the daily retention job drops expired
  metering partitions itself.
- If it connects with the least-privilege application role, the DROP is
  refused (SQLSTATE 42501): `retention.Cleanup` records the reason in
  `Report.PartitionDropSkipped`, skips the DROP and still runs the row
  cleanups; the daily job reports `partition_drop_skipped` via
  `SignalRetention` and continues. Partition maintenance is then owned by the
  migration/owner role: the usage image bundles `/app/migrate`, so
  `kubectl -n <ns> exec deploy/usage -- /app/migrate partition -dsn "$DSN"`
  (with the migration DSN) or the Helm pre-upgrade `migrate` Job performs the
  partition DROP/CREATE (runbook.md §3.6).
- A retention cleanup error is non-fatal for the daily run: it is logged and
  reported via `SignalRetention` (detail `error: ...`), and the catalog probe
  still runs.

## Running

```sh
go run ./usage -f usage/etc/usage.yaml
```

## Testing

```sh
go test -race ./usage/...
```

Integration tests use the shared Compose stack (`TEST_DATABASE_URL`,
`TEST_REDIS_ADDR`; see `internal/dbtest`), create throwaway databases via
`dbtest.TempDB(t)`, namespace Redis streams/keys per test (never `FLUSHDB`)
and inject `internal/clock` fake clocks for the daily jobs. Coverage gate:
`internal/metering`, `usage/internal/{consumer,cost,jobs,probe,rebuild,retention,server}`
(≥80%, see `scripts/ci/coverage-packages.txt`).

Endpoints and the event/stream wire format: `API.md`.

## Observability (IMP-17)

- **Logs**: stdout JSON via `internal/obslog` with the unified field keys and
  one info summary log per HTTP request (`/healthz`, `/readyz`); metering
  alerts are logged with `signal`/`request_id`/`count` fields.
- **Tracing**: OTel server span per request; the consumer emits one `consume`
  span per batch with `db.insert` and `aggregate` child spans
  (`internal/metering` PGWriter); `otlpgrpc` exporter via
  `OTEL_EXPORTER_OTLP_ENDPOINT` / `OTEL_SAMPLING_RATIO` (prod 0.1, else 1.0).
- **Metrics** (`/metrics` on the internal `DevServer` port `6060`):
  `metering_stream_length`, `metering_consumer_lag`,
  `metering_xadd_failures_total`, `metering_spool_files`,
  `metering_dead_letter_length`, `metering_daily_reconciliation_diff`,
  plus `infra_dependency_up` / `infra_pg_pool_connections` refreshed on
  `/readyz`.
