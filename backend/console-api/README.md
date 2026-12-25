# console-api

Control-plane API service (`/console/api`), generated with goctl `--style go_zero`.
This directory is an IMP-01 skeleton: `/healthz`, `/readyz`, config and
`etc/console-api.yaml` (main port 8081, DevServer metrics 6060 with pprof off).
The full `/console/api` contract, handler/logic implementations and `API.md`
arrive with IMP-04 / IMP-05..08.

```sh
goctl api validate -api console-api.api
goctl api go -api console-api.api -dir . --style go_zero
go run . -f etc/console-api.yaml
```
