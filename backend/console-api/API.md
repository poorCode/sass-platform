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
  response `{"items":[...],"next_cursor":"..."|null}`.
- Errors: `{"error":{"message","type","param","code","request_id"}}`
  (`docs/api/console-api.md` §5).

## Endpoints (45 API endpoints + 2 health probes)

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
| org | GET | `/console/api/members` | `org.ListMembersHandler` | members (cursor) |
| org | PATCH | `/console/api/members/:id` | `org.PatchMemberHandler` | role change |
| org | DELETE | `/console/api/members/:id` | `org.RemoveMemberHandler` | remove member (last owner rejected) |
| org | POST | `/console/api/members/leave` | `org.LeaveOrgHandler` | leave current org |
| org | GET | `/console/api/invitations` | `org.ListInvitationsHandler` | invitations (cursor) |
| org | POST | `/console/api/invitations` | `org.CreateInvitationHandler` | create invite → link + one-time token |
| org | POST | `/console/api/invitations/:id/resend` | `org.ResendInvitationHandler` | rotate token (max 3 resends) |
| org | DELETE | `/console/api/invitations/:id` | `org.RevokeInvitationHandler` | revoke invite |
| projects | GET | `/console/api/projects` | `projects.ListProjectsHandler` | project list (cursor) |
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
| callrecords | GET | `/console/api/call-records` | `callrecords.ListCallRecordsHandler` | call records (filters, cursor, default 24h) |
| callrecords | GET | `/console/api/call-records/:request_id` | `callrecords.GetCallRecordHandler` | call record detail (+ UsageEvent link) |
| models | GET | `/console/api/models` | `models.ListModelsHandler` | callable models + current price (no `router_model_id`) |
| audit | GET | `/console/api/audit-events` | `audit.ListAuditEventsHandler` | audit events (Owner/Admin), filters + cursor |

> IMP-04 generates the handler/logic skeletons and types. The business logic
> is implemented in IMP-05..IMP-08 (IMP-05 auth/session, IMP-06 org/members/
> invitations, IMP-07 projects/API keys + Idempotency-Key). The remaining
> groups (quota, usage, callrecords, models, audit) are stubs until IMP-08.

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
`POST /invitations/:id/resend` (≤3), `DELETE /invitations/:id`. The other
groups remain generated stubs until IMP-07..08.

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
