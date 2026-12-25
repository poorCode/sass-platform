# console-api

Control-plane API service (`/console/api`), generated with goctl `--style go_zero`.
The full contract lives in `console-api.api` (43 endpoints across auth/session,
org/members/invitations, projects, API keys, quota, usage, call records, model
catalog and audit); handlers, logic stubs and types are generated from it.
Endpoint reference: `API.md`.

IMP-04 defines the contract and generated skeletons; behaviour is implemented
in IMP-05..IMP-08. `/healthz` and `/readyz` are the only implemented handlers
so far.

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
    config/         config.Config (rest.RestConf)
    handler/        generated handlers by group + routes.go
    logic/          generated logic stubs by group
    svc/            ServiceContext
    types/          generated request/response types
```
