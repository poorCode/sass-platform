# ops-api

Internal ops API service (`/ops/api`), generated with goctl `--style go_zero`.
This directory is an IMP-01 skeleton: `/healthz`, `/readyz`, config and
`etc/ops-api.yaml` (main port 8082, DevServer metrics 6060 with pprof off).
The full `/ops/api` contract, handler/logic implementations and `API.md`
arrive with IMP-04 / IMP-15.

```sh
goctl api validate -api ops-api.api
goctl api go -api ops-api.api -dir . --style go_zero
go run . -f etc/ops-api.yaml
```
