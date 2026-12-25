# ops-api

Internal ops API service (`/ops/api`), generated with goctl `--style go_zero`.
The full contract lives in `ops-api.api` (22 endpoints across auth, models and
prices, orgs, project quotas and users); handlers, logic stubs and types are
generated from it. Endpoint reference: `API.md`.

IMP-04 defines the contract and generated skeletons; behaviour is implemented
in IMP-15. `/healthz` and `/readyz` are the only implemented handlers so far.
The service is internal-network only (no public entry) and has its own
`ops_users`/`ops_sessions` identity, separate from the tenant console.

```sh
goctl api validate -api ops-api.api
goctl api go -api ops-api.api -dir . --style go_zero
go run . -f etc/ops-api.yaml
```

Layout:

```
ops-api/
  ops-api.api       contract (22 /ops/api endpoints + 2 health probes)
  API.md            endpoint reference + error codes + examples
  etc/              ops-api.yaml (port 8082, DevServer metrics 6060, pprof off)
  internal/
    config/         config.Config (rest.RestConf)
    handler/        generated handlers by group + routes.go
    logic/          generated logic stubs by group
    svc/            ServiceContext
    types/          generated request/response types
```
