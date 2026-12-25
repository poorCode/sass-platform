# console-api

Control-plane API service (`/console/api`), generated with goctl `--style go_zero`.
The full contract lives in `console-api.api` (43 endpoints across auth/session,
org/members/invitations, projects, API keys, quota, usage, call records, model
catalog and audit); handlers, logic stubs and types are generated from it.
Endpoint reference: `API.md`.

IMP-04 defines the contract and generated skeletons. IMP-05 implements the
auth/session endpoints (login, logout, accept-invite, change-password,
forgot-password, reset-password, session, session/org) in `internal/auth`,
`internal/middleware`, `internal/handler/{auth,session}` and
`internal/server` (server wiring + global middleware), plus `/healthz` and
`/readyz`. IMP-06 implements the org/members/invitations group
(`GET/PATCH /org`, `/members*`, `/invitations*`) in `internal/org`,
`internal/rbac` (role matrix) and `internal/middleware/rbac_middleware.go`.
The remaining groups are generated stubs until IMP-07..08.

```sh
goctl api validate -api console-api.api
goctl api go -api console-api.api -dir . --style go_zero
go run . -f etc/console-api.yaml
```

Layout:

```
console-api/
  console-api.api   contract (43 /console/api endpoints + 2 health probes)
  API.md            endpoint reference + error codes + examples
  etc/              console-api.yaml (port 8081, DevServer metrics 6060, pprof off)
  internal/
    auth/           console session service: password policy, Argon2id, session
                    (Redis hot path + PG), CSRF derivation, failure counter,
                    accept-invite, reset-password, cookies
    config/         config.Config (rest.RestConf + DatabaseURL/Redis/Auth)
    handler/        generated handlers by group + routes.go
    logic/          generated logic by group (auth/session implemented)
    middleware/     AuthMiddleware + CSRFMiddleware + RBACMiddleware
    org/            org/member/invitation business logic (IMP-06)
    server/         server.New: routes + global middleware + httpx hooks
    svc/            ServiceContext
    types/          generated request/response types
```
