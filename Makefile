# Top-level developer entry points. CI runs the same command sequences
# (docs/operations/testing-strategy.md §5).

SHELL := /usr/bin/env bash
COMPOSE_FILE := $(CURDIR)/backend/docker-compose.test.yml

# Connection addresses for the test stack; exported so every recipe inherits
# them without repeating the values.
TEST_DATABASE_URL ?= postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable
TEST_REDIS_ADDR ?= 127.0.0.1:16379
export TEST_DATABASE_URL TEST_REDIS_ADDR

.PHONY: bootstrap test test-web test-web-e2e test-integration compose-up compose-down compose-clean migrate build lint helm-lint coverage-gate dev-up dev-down dev-restart

## bootstrap: one-time fresh-checkout setup (initialise the .ai-context submodules)
bootstrap:
	git submodule update --init --depth 1

## test: backend unit + contract + integration tests (expects the test stack).
## Runs the same go test command as CI but NOT the coverage gate (`make
## coverage-gate`, package list in scripts/ci/coverage-packages.txt) and
## requires Helm v4.3.3 on PATH for backend/deploy's helm lint/template manifest
## tests; see docs/operations/testing-strategy.md §5 and `make helm-lint`.
test:
	cd backend && go test -race ./...

## coverage-gate: run the backend suite and enforce the >=80% line-coverage
## threshold on the critical packages listed in scripts/ci/coverage-packages.txt
## (the same list and script CI's `backend` job uses).
coverage-gate:
	cd backend && go test -race -coverprofile=coverage.out ./... && ../scripts/ci/check-coverage.sh coverage.out
	@rm -f backend/coverage.out

## test-web: web unit tests (Vitest)
test-web:
	cd web && pnpm test

## test-web-e2e: install Playwright Chromium if missing, then run E2E (desktop + mobile).
## The Playwright webServer starts the real console-api + seeded DB via
## web/scripts/e2e-backend.mjs (starting the compose stack if it is not up).
test-web-e2e:
	cd web && pnpm exec playwright install chromium && pnpm test:e2e

## compose-up: start PG + Redis for integration tests
compose-up:
	docker compose -f $(COMPOSE_FILE) up -d --wait

## compose-down: stop PG + Redis and drop their volumes
compose-down:
	docker compose -f $(COMPOSE_FILE) down -v

## compose-clean: drop leftover test databases (sass_tmp_* from killed test
## runs, sass_platform_e2e_* from E2E runs) without restarting the stack.
## Keeps sass_platform_test_v1 and the postgres/template databases. Databases
## in use are skipped by Postgres (no WITH FORCE here).
compose-clean:
	@docker compose -f $(COMPOSE_FILE) exec -T postgres \
		psql -U sass -d postgres -tAc "SELECT format('DROP DATABASE IF EXISTS %I;', datname) FROM pg_database WHERE datname LIKE 'sass_tmp_%' OR datname LIKE 'sass_platform_e2e_%'" \
		| docker compose -f $(COMPOSE_FILE) exec -T postgres psql -U sass -d postgres

## test-integration: start the test stack, run migrations, run tests, stop the stack
test-integration: compose-up
	@trap 'docker compose -f $(COMPOSE_FILE) down -v' EXIT; \
	cd backend && \
	go run ./cmd/migrate migrate && \
	go test -race ./...

## migrate: apply migrations to the Compose test stack
migrate: compose-up
	cd backend && go run ./cmd/migrate migrate

## build: compile all Go binaries
build:
	cd backend && go build ./...

## helm-lint: helm lint/template the sass-platform chart for staging and prod
helm-lint:
	helm lint deploy/helm/sass-platform -f deploy/helm/sass-platform/values-staging.yaml
	helm lint deploy/helm/sass-platform -f deploy/helm/sass-platform/values-prod.yaml
	helm template sass-platform deploy/helm/sass-platform -f deploy/helm/sass-platform/values-staging.yaml > /dev/null
	helm template sass-platform deploy/helm/sass-platform -f deploy/helm/sass-platform/values-prod.yaml > /dev/null

## lint: gofmt check + go vet + goctl api validate + web lint
lint:
	@out="$$(cd backend && gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	cd backend && go vet ./...
	goctl api validate -api backend/console-api/console-api.api
	goctl api validate -api backend/ops-api/ops-api.api
	cd web && pnpm lint

## dev-up: start the local dev runtime (dev Redis :16380 + Go services + web :3000).
## State, logs and pid files live in .dev/; see README「本地开发环境」.
dev-up: compose-up
	scripts/dev/dev-up.sh

## dev-down: stop the processes started by `make dev-up` (leaves compose running).
dev-down:
	scripts/dev/dev-down.sh

## dev-restart: rebuild and restart one Go service, e.g. `make dev-restart SVC=console-api`.
dev-restart:
	scripts/dev/dev-restart.sh $(SVC)
