# usage API and stream contract

The usage deployment unit has no public API (`docs/operations/deployment.md`
§2.1). Its HTTP surface is two probes; its real interfaces are the Redis Stream
and PostgreSQL contracts below (IMP-12,
`docs/architecture/data-plane-gateway.md` §6, `docs/data/metering-model.md`
§4–§5, ADR-0011).

## HTTP endpoints

| Method | Path | Response |
|---|---|---|
| GET | `/healthz` | `200 {"status":"ok"}` — process liveness |
| GET | `/readyz` | `200 {"status":"ok"}` when PostgreSQL and Redis are reachable; `503` with the `/v1`-style `service_unavailable` envelope otherwise |

Example:

```sh
curl -s http://127.0.0.1:8083/healthz
# {"status":"ok"}
curl -s http://127.0.0.1:8083/readyz
# {"status":"ok"}
```

Metrics (go-zero DevServer, internal only):

```sh
curl -s http://127.0.0.1:6060/metrics | head
```

## Redis Stream `metering:events` (producer: gateway)

Gateway events are `XADD`ed as fields:

| Field | Required | Value |
|---|---|---|
| `call_record` | yes | JSON object (`metering.CallRecord`): `request_id, org_id, project_id, api_key_id, client_request_id?, upstream_request_id?, endpoint, stream, model?, http_status, error_code?, error_message?, latency_ms, ttft_ms?, metered, usage_note?, token_snapshot?, upstream_error?, recorded_at` |
| `usage_event` | no (only metered calls) | JSON object (`metering.UsageEvent`): `request_id, org_id, project_id, api_key_id, model_id, model_name, input_tokens, output_tokens, cache_read_tokens, total_tokens, estimated, status, upstream_usage?, event_time` |

Metering rules (`docs/data/metering-model.md` §2):

| Outcome | UsageEvent | CallRecord `metered` | `usage_note` |
|---|---|---|---|
| Success (incl. normal stream end) | actual usage | `true` | absent |
| Platform rejection (401/403/429/400/404/413) | none | `false` | `preflight_rejected` |
| Upstream fails before first token | none | `false` | absent |
| Interrupted after generation started (client disconnect, upstream mid-stream error, shutdown timeout) | `status=interrupted`; upstream usage if supplied, else estimated (`estimated=true`) | `true` | `usage_missing_interrupted` when estimated |

Estimation (`internal/estimator`): local tokenizer for the model family, else
`ceil(bytes/4)`; never calls an upstream tokenizer endpoint.

`call_records.upstream_error` keeps only `type`, `code`, `message` (truncated
to ≤1KB total), scrubbed via `redact.Scrub`; `error_message` is platform text,
also scrubbed. Neither contains `Authorization`, API keys or cookies.

### Delivery fallback (gateway, ADR-0011 / T-MT-04)

1. `XADD metering:events` (approximate `MAXLEN`);
2. on failure → direct PG write with short retry (`Metering.PGRetries`,
   same transactional dedup + detail rows + incremental aggregates);
3. if PG also fails → one JSON file per event in `Metering.SpoolDir`
   (atomic temp+rename), with a structured alert;
4. the gateway's spool replay task (`Metering.ReplayInterval`) replays spool
   files into PG (idempotent by `request_id`) and deletes each file after
   success; corrupt files are moved to `.corrupt` for inspection.

Metering never fails the request: every failure is logged and the response is
already written.

## Consumer transaction (usage)

```
BEGIN;
INSERT INTO call_record_keys (request_id, recorded_at) VALUES ($1,$2)
    ON CONFLICT (request_id) DO NOTHING;           -- claim; only when 1 row:
  INSERT INTO call_records (...);
INSERT INTO usage_event_keys (request_id, event_time) VALUES ($1,$2)
    ON CONFLICT (request_id) DO NOTHING;           -- claim; only when 1 row:
  INSERT INTO usage_events (...);
  INSERT INTO usage_aggregates (hour bucket, day bucket) ... ON CONFLICT DO UPDATE (additive);
COMMIT;
XACK metering:events usage <ids...>
```

- Duplicate message: claim affects 0 rows → dropped and counted; the detail
  rows and aggregates are not touched.
- Same `request_id`, different payload: first payload kept, `payload_mismatch`
  signal/alert emitted.
- Out-of-order / late events: accepted (no watermark); aggregates are pure
  addition.
- Crash before `XACK`: `XAUTOCLAIM` reclaims the pending message and the
  transaction is replayed safely (claims already exist → no double count).
- Delivery count > `Consumer.MaxRetries`: message is `XADD`ed to
  `metering:dead` with `original_id` and `reason`, then `XACK`ed.

### Dead-letter stream `metering:dead`

| Field | Value |
|---|---|
| `original_id` | stream entry ID in `metering:events` |
| `reason` | why the message was dead-lettered |
| `call_record` / `usage_event` | original payload fields, copied verbatim |

## Signals / alerts (Observer)

The `metering.Observer` seam receives typed `Signal`s for structured logs
(IMP-17 maps them to Prometheus counters/alerts):

`xadd_failed`, `pg_direct_write`, `pg_direct_failed`, `spooled`, `replayed`,
`replay_failed`, `duplicate`, `payload_mismatch`, `dead_letter`,
`consumer_error`, `reconcile_diff`, `catalog_mismatch`, `retention`, `rebuild`.

## Scheduled jobs

See `README.md` § Daily jobs. All are callable directly as Go functions that
accept an injected `clock.Clock` / `now` time (`jobs.Runner.RunDaily`,
`rebuild.Day`, `rebuild.BeforeAndEarlier`, `retention.Cleanup`,
`ptcost.PriceVersionAt`, `probe.Prober.Run`).

### Cost calculation

```
cost_micro = round_half_up(input_tokens  / 1e6 × input_price)
           + round_half_up(output_tokens / 1e6 × output_price)
           + round_half_up(cache_read_tokens / 1e6 × cache_read_price)
```

Price version = the `model_prices` row whose `[effective_from, effective_to)`
contains the `UsageEvent.event_time` (open-ended when `effective_to` is NULL),
resolved by the shared `internal/ptcost.PriceVersionAt` (the same lookup the
gateway catalog snapshot uses for its current price). All amounts are integer
micro-units (1 USD = 1,000,000 micro). `UsageEvent` stores no money column;
cost is computed at query/reconciliation time.

### Retention and cleanup

| Data | Retained | Action |
|---|---|---|
| `call_records` | 90 days | whole-month partition `DROP` (from bucket end) + dedup key prune |
| `usage_events` / `usage_aggregates` | 24 months | whole-month partition `DROP` |
| `sessions` / `ops_sessions` | expired or revoked + 30 days | `DELETE` |
| `password_reset_tokens` | expired or used + 7 days | `DELETE` |
| `invitations` | terminal + 90 days | `DELETE` |
| `users` | soft-deleted + 30 days | hard `DELETE` (cascades) |
| `audit_events` / `ops_audit_events` | 24 months | **not touched by usage** (platform partition job) |

Dropped partition ranges and row counts are logged to the operational log
(`usage jobs: retention dropped partition ...`). Metering and audit facts are
never deleted when a tenant (organization / project / user) is deleted
(ADR-0002).
