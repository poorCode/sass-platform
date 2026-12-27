# console-api API (`/console/api`)

Contract: `console-api.api` (validated with `goctl api validate`).
Design source: `docs/api/console-api.md` (§2 endpoints, §4 pagination,
§5 error codes, §7 tenant/status semantics, §9 audit), ADR-0014/0015.

- Prefix `/console/api`, no URL version. Session cookie only
  (`__Host-` cookie, `HttpOnly; Secure; SameSite=Lax`). No API keys/PAT.
- Only `application/json`; CSRF double check (`X-CSRF-Token` + Origin/Referer)
  on every write; `x-request-id` on every response.
- All endpoints act on the session's current Organization; `org_id` never
  appears in URLs or parameters (ADR-0014).
- Cursor pagination: `limit` default 50 max 100, opaque base64url `cursor`,
  response `{"items":[...],"next_cursor":"..."|null}`. List endpoints
  (`/members`, `/invitations`, `/projects`, `/models`) accept `q`: a
  case-insensitive literal substring match (`ILIKE`, wildcards escaped) on
  email / email / name / model_name.
- Errors: `{"error":{"message","type","param","code","request_id"}}`
  (`docs/api/console-api.md` §5).

## Endpoints (59 API endpoints + 2 health probes)

| Group | Method | Path | Handler | Logic |
|---|---|---|---|---|
| health | GET | `/healthz` | `health.HealthzHandler` | liveness probe |
| health | GET | `/readyz` | `health.ReadyzHandler` | readiness probe |
| auth | POST | `/console/api/auth/login` | `auth.LoginHandler` | email + password → session cookie + `{user, orgs, current_org_id, csrf_token}` |
| auth | POST | `/console/api/auth/accept-invite` | `auth.AcceptInviteHandler` | set password/create account or accept as existing user |
| auth | POST | `/console/api/auth/forgot-password` | `auth.ForgotPasswordHandler` | reserved, v1 disabled (404) |
| auth | POST | `/console/api/auth/reset-password` | `auth.ResetPasswordHandler` | one-time reset token (1h), no login/CSRF, IP rate-limited |
| session | POST | `/console/api/auth/logout` | `session.LogoutHandler` | delete current session (clears cookie) |
| session | POST | `/console/api/auth/change-password` | `session.ChangePasswordHandler` | re-auth with current password; revoke all sessions, re-login current session |
| session | GET | `/console/api/session` | `session.SessionHandler` | current user + org + role + CSRF token + orgs |
| session | POST | `/console/api/session/org` | `session.SwitchOrgHandler` | switch current org (active Membership; audited) |
| auth | POST | `/console/api/client-errors` | `auth.ClientErrorsHandler` | unauthenticated, rate-limited, whitelisted fields, not stored |
| auth | GET | `/console/api/auth/invitations/:token` | `auth.GetInvitationPreviewHandler` | unauthenticated invite token preview (status/org/inviter/role/has_account) |
| auth | GET | `/console/api/auth/reset-password/:token` | `auth.ValidateResetTokenHandler` | unauthenticated reset token validation `{valid}` (no token-state distinction) |
| org | GET | `/console/api/org` | `org.GetOrgHandler` | current org |
| org | PATCH | `/console/api/org` | `org.PatchOrgHandler` | rename current org |
| org | GET | `/console/api/members` | `org.ListMembersHandler` | members (cursor, `q` email search; Owner/Admin also `personal_quota` + `pending_quota_request`) |
| org | PATCH | `/console/api/members/:id` | `org.PatchMemberHandler` | role change |
| org | PATCH | `/console/api/members/:id/personal-quota` | `org.PatchMemberPersonalQuotaHandler` | set member personal quota (Owner/Admin; audited; instant) |
| org | DELETE | `/console/api/members/:id` | `org.RemoveMemberHandler` | remove member (last owner rejected) |
| org | POST | `/console/api/members/leave` | `org.LeaveOrgHandler` | leave current org |
| org | GET | `/console/api/invitations` | `org.ListInvitationsHandler` | invitations (cursor, `q` email search) |
| org | POST | `/console/api/invitations` | `org.CreateInvitationHandler` | create invite → link + one-time token |
| org | POST | `/console/api/invitations/:id/resend` | `org.ResendInvitationHandler` | rotate token (max 3 resends) |
| org | DELETE | `/console/api/invitations/:id` | `org.RevokeInvitationHandler` | revoke invite |
| projects | GET | `/console/api/projects` | `projects.ListProjectsHandler` | project list (cursor, `q` name search) |
| projects | POST | `/console/api/projects` | `projects.CreateProjectHandler` | create project |
| projects | GET | `/console/api/projects/:id` | `projects.GetProjectHandler` | project detail |
| projects | PATCH | `/console/api/projects/:id` | `projects.PatchProjectHandler` | rename project |
| projects | POST | `/console/api/projects/:id/archive` | `projects.ArchiveProjectHandler` | archive (read-only; keys fail auth) |
| projects | POST | `/console/api/projects/:id/unarchive` | `projects.UnarchiveProjectHandler` | restore active |
| projects | DELETE | `/console/api/projects/:id` | `projects.DeleteProjectHandler` | soft-delete + revoke keys |
| keys | GET | `/console/api/projects/:id/keys` | `keys.ListKeysHandler` | key metadata (cursor, no plaintext) |
| keys | POST | `/console/api/projects/:id/keys` | `keys.CreateKeyHandler` | create key; plaintext returned once; max 20 non-revoked |
| keys | PATCH | `/console/api/keys/:id` | `keys.RenameKeyHandler` | rename key |
| keys | POST | `/console/api/keys/:id/disable` | `keys.DisableKeyHandler` | disable (immediate) |
| keys | POST | `/console/api/keys/:id/enable` | `keys.EnableKeyHandler` | enable |
| keys | POST | `/console/api/keys/:id/rotate` | `keys.RotateKeyHandler` | atomic new key + revoke old |
| keys | DELETE | `/console/api/keys/:id` | `keys.RevokeKeyHandler` | revoke (terminal) |
| keys | GET | `/console/api/keys/:id/events` | `keys.KeyEventsHandler` | audit events for this key (cursor) |
| quota | GET | `/console/api/projects/:id/quota` | `quota.GetQuotaHandler` | effective quota + 30d peak (v1 read-only) |
| usage | GET | `/console/api/usage` | `usage.GetUsageHandler` | usage buckets (hour/day, ≤366 days) |
| usage | GET | `/console/api/usage/summary` | `usage.GetUsageSummaryHandler` | overview KPIs + series |
| usage | POST | `/console/api/usage/exports` | `usage.CreateUsageExportHandler` | async CSV export job |
| usage | GET | `/console/api/usage/exports/:id` | `usage.GetUsageExportHandler` | export job status + download URL |
| usage | GET | `/console/api/usage/exports/:id/download` | `usage.DownloadUsageExportHandler` | stream completed CSV export |
| callrecords | GET | `/console/api/call-records` | `callrecords.ListCallRecordsHandler` | call records (filters, cursor, default 24h) |
| callrecords | GET | `/console/api/call-records/:request_id` | `callrecords.GetCallRecordHandler` | call record detail (+ UsageEvent link) |
| models | GET | `/console/api/models` | `models.ListModelsHandler` | callable models + current price + pt multiplier/discounted pt prices (`sort`, `budget`, `q`; no `router_model_id`) |
| models | GET | `/console/api/models/summary` | `models.GetModelSummaryHandler` | callable / non-budget counts + max/min current input price |
| audit | GET | `/console/api/audit-events` | `audit.ListAuditEventsHandler` | audit events (Owner/Admin), filters + cursor |
| personal | GET | `/console/api/personal/api-key` | `personal.GetPersonalAPIKeyHandler` | own Personal API Key metadata (masked; never plaintext) + `has_active_project` |
| personal | POST | `/console/api/personal/api-key` | `personal.CreatePersonalAPIKeyHandler` | create own key bound to earliest active Project (201; plaintext once; 409 if exists/no active project) |
| personal | POST | `/console/api/personal/api-key/rotate` | `personal.RotatePersonalAPIKeyHandler` | rotate: new key + revoke old (200; plaintext once; 409) |
| personal | GET | `/console/api/personal/quota` | `personal.GetPersonalQuotaHandler` | own effective personal quota, used/remaining, source, period, month KPI |
| personal | GET | `/console/api/personal/usage` | `personal.GetPersonalUsageHandler` | own usage + pt spend (hour/day buckets, totals, by_model; `model`, ≤30 days) |
| personal | POST | `/console/api/personal/quota-requests` | `personal.CreatePersonalQuotaRequestHandler` | submit own Quota Request (201; 409 if pending; Idempotency-Key) |
| personal | GET | `/console/api/personal/quota-requests` | `personal.ListPersonalQuotaRequestsHandler` | own Quota Requests (all statuses, cursor) |
| personal | POST | `/console/api/personal/quota-requests/:id/cancel` | `personal.CancelPersonalQuotaRequestHandler` | cancel own pending request |
| quotarequests | GET | `/console/api/quota-requests` | `quotarequests.ListQuotaRequestsHandler` | org Quota Requests (Owner/Admin; `status` filter default pending; cursor) |
| quotarequests | POST | `/console/api/quota-requests/:id/approve` | `quotarequests.ApproveQuotaRequestHandler` | approve (sets member quota; audited; instant; not own request) |
| quotarequests | POST | `/console/api/quota-requests/:id/reject` | `quotarequests.RejectQuotaRequestHandler` | reject with optional note (quota unchanged; not own request) |

> IMP-04 generates the handler/logic skeletons and types. The business logic
> is implemented in IMP-05..IMP-08 (IMP-05 auth/session, IMP-06 org/members/
> invitations, IMP-07 projects/API keys + Idempotency-Key, IMP-08 quota /
> usage + exports / call records / models / audit / client-errors).

## Projects and API keys (IMP-07)

- Status codes: reads 200, creates 201 (`POST /projects`, `POST
  /projects/:id/keys`, `POST /keys/:id/rotate`, `POST /invitations`); other
  writes return the updated resource with 200; `DELETE /keys/:id` and `DELETE
  /projects/:id` return 200 `{"status":"ok"}`.
- Project names are unique among non-deleted projects of the org (`409
  conflict`); archived projects are read-only — every write (rename, key
  write, delete, archive again) is `409 project_archived` until unarchived.
  `DELETE /projects/:id` requires the caller's current `password` (`400
  validation_failed` when missing, `401 invalid_credentials` when wrong),
  soft-deletes the project and its keys and revokes active/disabled keys.
- Key lifecycle: `sk-` + 43 base62 (only SHA-256 + `last4` stored; plaintext
  returned once on create/rotate); `active ↔ disabled`; `revoked` terminal
  (`409 invalid_state_transition` on disable/enable/rotate/rename of a revoked
  key); optional `expires_at` must be in the future and at most 1 year
  (`400 validation_failed` param `expires_at`); at most 20 non-revoked keys
  per project (`409 conflict`); rotate atomically creates the replacement key
  (inheriting name and `expires_at`) and revokes the old one.
- `GET /keys/:id/events` requires Owner/Admin (`AuditRead`) and returns the
  `api_key` audit rows for that key, newest first, cursor-paginated.
- `Idempotency-Key` (optional, ≤128 chars; >128 `400 validation_failed` param
  `Idempotency-Key`) on `POST /projects`, `POST /projects/:id/keys`, `POST
  /keys/:id/rotate`, `POST /invitations` (and IMP-08's `POST /usage/exports`):
  Redis record scoped to `(org_id, endpoint + path, key)` + body SHA-256,
  TTL 24h; same key + same body replays the stored response (including the
  one-time secret); same key + different body is `409 idempotency_conflict`;
  error responses (≥400) are not cached.
- Gateway auth cache: every key create/disable/enable/rotate/revoke and every
  project archive/unarchive/delete deletes `apikey:auth:<sha256>` entries
  (`internal/apikey`) so the gateway sees state changes immediately.
- Audit: `project.created|renamed|archived|unarchived|deleted` and
  `api_key.created|rotated|renamed|disabled|enabled|revoked` with the
  before/after whitelist (`name`/`status`/`last4`/`expires_at`, never the
  plaintext), written in the same transaction as the change.

## Configuration

`etc/console-api.yaml` (env via `conf.UseEnv()`, plain `${ENV}` placeholders):

```yaml
Name: console-api
Host: 0.0.0.0
Port: 8081
Mode: pro
DatabaseURL: "${DATABASE_URL}"
Redis:
  Host: "${REDIS_ADDR}"
  Type: node
Auth:
  SiteOrigin: "${SITE_ORIGIN}"
  SessionSecret: "${SESSION_SECRET}"
PersonalQuota:
  DefaultMonthlyPTMicro: 200000000   # optional; 200 pt default
DevServer:
  Port: 6060
  EnableMetrics: true
  EnablePprof: false
```

Local run (Compose stack):

```sh
export DATABASE_URL='postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable'
export REDIS_ADDR='127.0.0.1:16379'
export SITE_ORIGIN='http://localhost:3000'
export SESSION_SECRET='dev-session-secret'
go run . -f etc/console-api.yaml
```

Middleware: `RequestID` (all responses carry `x-request-id`), `CookieJar`,
`SecurityHeaders` and `RequireJSON` are global; `AuthMiddleware` +
`CSRFMiddleware` + `RBACMiddleware` are attached by the generated `routes.go`
to every protected group (`session`, `org`, `projects`, `keys`, `quota`,
`usage`, `callrecords`, `models`, `audit`); the public `auth` group (login /
accept-invite / forgot-password / reset-password / client-errors) and the
health probes have no auth/CSRF/RBAC. `GET /session`, `POST /auth/logout`
remain reachable while the current org is suspended (403
`organization_suspended` for everything else).

`RBACMiddleware` (`internal/middleware/rbac_middleware.go`) maps each
protected route to a permission family from `docs/api/console-api.md` §3
(`internal/rbac`: `Read`, `APIKeyWrite`, `ProjectManage`, `MemberManage`,
`OrgManage`, `OwnerManage`, `AuditRead`, `SelfManage`) and re-reads the
caller's live membership role from the database on every request — so role
changes and removals take effect immediately (T-ISO-04). Unauthorized roles
get 403 `forbidden`; unknown routes fail closed (500 `internal_error`).

IMP-05 implements the auth/session endpoints (`internal/auth` service,
`internal/middleware`, `internal/handler/auth`, `internal/handler/session`).
IMP-06 implements the org / members / invitations group (`internal/org`
service, `internal/rbac` matrix, `internal/logic/org`, `internal/handler/org`):
`GET/PATCH /org`, `GET /members`, `PATCH/DELETE /members/:id`,
`POST /members/leave`, `GET/POST /invitations`,
`POST /invitations/:id/resend` (≤3), `DELETE /invitations/:id`.

IMP-08 implements quota, usage, call records, model catalog read, audit
events and client-errors (`internal/quota`, `internal/usage`,
`internal/callrecords`, `internal/catalog`, `internal/audit`,
`internal/clienterrors`, `internal/timeparams`):

- `GET /projects/:id/quota`: effective quota (the project's `quotas` row or
  the platform default 600 RPM / 200k TPM / 50 concurrency / 10M monthly
  tokens) + `peak_30d` = max daily requests/tokens over the last 30 UTC days
  from `usage_aggregates` (day granularity). Read-only; cross-org 404.
- `GET /usage`: `granularity=hour|day` (default `day`), `dimension=project|key|model`
  (default `project`), filters `project`/`key`/`model` (id or public
  `model_name`), `from`/`to` RFC 3339 UTC (default last 7 days, max 366 days);
  buckets ascending by `bucket_start` (then dimension value). Errors →
  `400 validation_failed` with `param`.
- `GET /usage/summary`: `range=24h|7d|30d|90d` (default `24h`) → `requests`,
  `total_tokens`, `error_rate`, `avg_latency_ms` and a `series` (hour buckets
  for 24h/7d, day buckets for 30d/90d) computed from `call_records`
  (`http_status >= 400 OR error_code IS NOT NULL` counts as an error).
- `POST /usage/exports`: creates an async UsageEvent-level CSV export over
  `from`/`to` (required, UTC, ≤366 days; optional `granularity`, `project`,
  `key`, `model`), row cap 1,000,000 (exceeded → `400 validation_failed` param
  `to`), returns **201** `ExportJobResp` with status `pending`, accepts
  `Idempotency-Key` (replays the same job id). A background worker builds the
  CSV and stores it in PostgreSQL (`usage_exports.file_data`, migration
  000008) so any replica can serve the download; it claims the row atomically
  (`pending → running RETURNING id`) so two replicas never run the same job;
  failures mark the job `failed` with an error message; pending and stale
  `running` jobs (> 30min) are recovered at server startup. Rows past
  `expires_at` + 7 days are deleted by the usage retention job (the CSV bytes
  live in PG; a ~1M-row export can be tens of MB).
- `GET /usage/exports/:id`: status (`pending|running|completed|failed`; a
  completed job past `expires_at` reports `expired` with no download URL) +
  `download_url` + `row_count` + `completed_at`; cross-org/unknown → 404.
- `GET /usage/exports/:id/download`: authenticated session read (same `Read`
  permission) streaming `text/csv` (`Content-Disposition: attachment`); not
  ready → `409 conflict`; expired/cross-org/unknown → 404.
- `GET /call-records`: filters `project`/`key`/`model`/`status`
  (`2xx|4xx|5xx|error` or exact code)/`error_code`/`request_id`/`from`/`to`
  (default last 24h), `limit` (default 50 max 100), opaque `cursor`, `sort`
  whitelist `recorded_at` (default, newest first) or `latency_ms` (prefix `-`
  for descending; any other field → `400 validation_failed` param `sort`).
- `GET /call-records/:request_id`: the record detail (token snapshot,
  `usage_note`, `upstream_error`) plus `usage_event_found` and the
  `usage_event` locator (`request_id`, `found`, `status` from `usage_events`);
  cross-org/unknown → 404.
- `GET /models`: `active` + `deprecated` models with the price version effective now
  (`effective_from <= now < effective_to`), `billing_unit=per_1m_tokens`,
  `pt_multiplier_micro`, and discounted pt unit prices (`pt_input_price`,
  `pt_output_price`, `pt_cache_read_price`, `pt_cache_write_price` — current
  price × multiplier half-up; null when the source price or current version is
  null). `q` is a case-insensitive substring on `model_name`; `sort=name|price`
  (default `name`; `price` = current input price ascending, ties by
  `model_name`, no-price models last; cursor tagged with the sort key);
  `budget=all|non_budget|budget` (`non_budget` = multiplier 0). Invalid
  `sort`/`budget`/mismatched cursor → 400 `validation_failed`.
  `router_model_id` is never exposed; `disabled`/`retired` are hidden.
- `GET /models/summary`: `available_count`, `non_budget_count`,
  `max_input_price` / `min_input_price` (`{model_name, input_price}` or null;
  counts cover all callable models, extremes only those with a current price).
  RBAC: any active member (`Read`).
- `GET /audit-events`: Owner/Admin only (Developer/Viewer 403 `forbidden`);
  filters `from`/`to`/`actor`/`action`/`target` (`type:id` or bare id), cursor
  pagination (`created_at DESC, event_id DESC`); returns `before`/`after` as
  stored (already whitelisted + email-masked at write time) and full `ip` /
  `user_agent`.
- `GET /members`: `last_login_at` is returned to Owner/Admin and omitted for
  Developer/Viewer (T-AUD-09). Owner/Admin also receive each member's
  `personal_quota: {monthly_pt_micro, used_pt_micro, source}` (effective quota
  for the current UTC month, used pt from the `usage_costs` ledger, source
  `set` | `default`) and `pending_quota_request: {request_id,
  requested_pt_micro, created_at}` when the member has a pending Quota
  Request; Developer/Viewer omit both entirely (not null).
- Quota Requests (PQ-07; GLOSSARY.md Quota Request, ADR-0023):
  `POST /personal/quota-requests` `{requested_pt_micro (> 0 integer), reason
  (trimmed 1..500)}` → 201, 409 `conflict` when the caller already has a
  pending request (partial unique index), 400 `validation_failed` param
  `requested_pt_micro` | `reason`, optional `Idempotency-Key`, audit
  `quota_request.create`; `GET /personal/quota-requests` own rows all statuses
  created_at DESC cursor; `POST /personal/quota-requests/:id/cancel` own
  pending only (409 `conflict` otherwise, 404 for others/cross-org), audit
  `quota_request.cancel`. Owner/Admin: `GET /quota-requests` (`status` =
  pending (default) | approved | rejected | cancelled | all, invalid 400
  `validation_failed` param `status`; items include applicant `user_id` +
  `email`), `POST /quota-requests/:id/approve` (pending only else 409; own
  request 403; sets `personal_quotas.monthly_pt_micro = requested_pt_micro` +
  `updated_by` in the same transaction, audit `quota_request.approve` with
  before/after `monthly_pt_micro`/`source`/`requested_pt_micro`/`status`/
  `reason`, deletes `quota:personal:cfg:<org_id>:<user_id>` after commit),
  `POST /quota-requests/:id/reject` `{note? (≤500)}` (pending only else 409;
  own request 403; quota unchanged, audit `quota_request.reject`)." 
- `PATCH /members/:id/personal-quota` (Owner/Admin; `:id` = `mem_id`): body
  `{monthly_pt_micro}` integer ≥ 0 in micro-pt (`0` = 禁止调用). Missing /
  non-numeric / non-integer / null / negative values → 400 `validation_failed`
  param `monthly_pt_micro`; cross-org, removed or unknown members → 404
  `not_found`; Developer/Viewer → 403 `forbidden`. Upserts `personal_quotas`
  (`updated_by` = caller) and writes audit `personal_quota.update`
  (`before`/`after` whitelisted to `monthly_pt_micro` + `source`) in one
  transaction; after commit deletes the personal quota config cache key
  `quota:personal:cfg:<org_id>:<user_id>` (`ratelimit.InvalidatePersonalQuota`)
  so the change takes effect immediately; lowering the quota does not
  interrupt in-flight requests. Returns the updated member summary.
- `GET /personal/quota` (any active role, own quota only): effective quota
  view for the current UTC calendar month (Quota Period) —
  `monthly_pt_micro` (row value, else platform default 200 pt =
  `200_000_000`), `used_pt_micro` (current month `usage_costs` sum),
  `remaining_pt_micro` (= quota − used, negative when overspent), `source`
  (`set` | `default`), `default_monthly_pt_micro`, `period_start`,
  `period_end`, `reset_at` (= `period_end`), `exhausted` (`used >= quota`;
  explicit 0 quota is exhausted) and `month` KPI
  `{requests, total_tokens, pt_micro, covered_models}` (from
  `usage_aggregates` day buckets with the `user_id` dimension and
  `usage_costs`). Personal quota config: `PersonalQuota.DefaultMonthlyPTMicro`
  (default `200000000` micro-pt; code fallback 200 pt when omitted).
- `GET /personal/usage` (any active role, own usage only): input
  `from`/`to` (RFC 3339 UTC, default `to` = now, `from` = `to − 24h`; `from < to`
  and span ≤ 30 days, else 400 `validation_failed` with `param=from`/`to` and
  message `time range must be at most 30 days`), `granularity=hour|day`
  (default `day`), optional `model` (internal `model_id` or public
  `model_name`; response `model` echoes the resolved internal id). Response
  `{granularity, from, to, model, totals, buckets, by_model}`: `totals` =
  `{requests, total_tokens, pt_micro, covered_models}`; `buckets` ascending by
  `bucket_start` with `{bucket_start, requests, total_tokens, pt_micro,
  models: [{model_id, model_name, requests, total_tokens, pt_micro}]}`;
  `by_model` = `[{model_id, model_name, requests, input_tokens,
  cache_read_tokens, total_tokens, cache_hit_rate, pt_micro, share}]`
  (`cache_hit_rate` = cache_read / (input + cache_read), `null` when the
  denominator is 0; `share` = model pt / range pt, 0 when range pt is 0).
  Requests/tokens come from `usage_aggregates` filtered by `user_id`; pt from
  the `usage_costs` ledger. Other members' and other orgs' rows never appear.
- `POST /client-errors`: unauthenticated, no CSRF, JSON only; whitelists
  `{route, message ≤1KB, stack ≤8KB, request_id?, user_agent ≤512}`, ignores
  extra keys, `route` must be a relative path starting with `/` (absolute
  URLs rejected), scrubs every logged field with `redact.Scrub`, never writes
  to the database and never logs/stores the IP (IP only keys the Redis rate
  limit: 30 reports/minute/IP → 429 `too_many_attempts` + `Retry-After`;
  Redis failure fails open); returns `200 {"status":"ok"}`.

## Regenerate

```sh
goctl api validate -api backend/console-api/console-api.api
goctl api go -api backend/console-api/console-api.api -dir backend/console-api --style go_zero
```

## Error codes

See `docs/api/console-api.md` §5 (`validation_failed`, `invalid_request`,
`unauthenticated`, `invalid_credentials`, `forbidden`, `csrf_failed`,
`organization_suspended`, `not_found`, `conflict`, `last_owner`,
`project_archived`, `invite_expired`, `idempotency_conflict`,
`too_many_attempts`, `internal_error`) and the v1 table in
`docs/api/v1-contract.md` §5.2. The typed error envelope lives in
`internal/apperror` (registered with `httpx.SetErrorHandlerCtx`).

## Example

```sh
curl -sS -X POST http://localhost:8081/console/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"owner@example.com","password":"correct-horse-battery"}'
```

## Testing

```sh
make test
make test-integration
```
