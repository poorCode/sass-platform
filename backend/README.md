# backend

Go module (Go 1.25.0 + `toolchain go1.26.12`, go-zero / goctl v1.11.0 — ADR-0018).

```
backend/
  console-api/    goctl (--style go_zero) placeholder for the control-plane API (/console/api)
  ops-api/        goctl (--style go_zero) placeholder for the internal ops API (/ops/api)
  cmd/
    fakerouter/   thin binary exposing internal/testutil/fakerouter scenarios
    migrate/      migration / seed-catalog entrypoint skeleton (engine lands with IMP-02)
  internal/
    dbtest/       TEST_DATABASE_URL / TEST_REDIS_ADDR defaults matching docker-compose.test.yml
    testutil/fakerouter/  shared fake Router scenarios (single source of truth)
  docker-compose.test.yml   PostgreSQL 17 + Redis 7 for integration runs
```

Commands (from the repo root):

```sh
make test              # go test -race ./... (expects the test stack; see make test-integration)
make test-integration  # start PG+Redis, migrate, run tests, tear down
make build
```

Regenerate a service after editing its `.api` contract:

```sh
goctl api validate -api backend/console-api/console-api.api
goctl api go -api backend/console-api/console-api.api -dir backend/console-api --style go_zero
```
