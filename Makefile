# Top-level developer entry points. CI runs the same command sequences
# (docs/operations/testing-strategy.md §5).

SHELL := /usr/bin/env bash
COMPOSE_FILE := $(CURDIR)/backend/docker-compose.test.yml
TEST_DATABASE_URL ?= postgres://sass:sass@127.0.0.1:15432/sass_platform_test_v1?sslmode=disable
TEST_REDIS_ADDR ?= 127.0.0.1:16379

.PHONY: test test-web test-integration compose-up compose-down migrate build lint

## test: backend unit + contract + integration tests (expects the test stack)
test:
	cd backend && go test -race ./...

## test-web: web unit tests (Vitest)
test-web:
	cd web && pnpm test

## compose-up: start PG + Redis for integration tests
compose-up:
	docker compose -f $(COMPOSE_FILE) up -d --wait

## compose-down: stop PG + Redis and drop their volumes
compose-down:
	docker compose -f $(COMPOSE_FILE) down -v

## test-integration: start the test stack, run migrations, run tests, stop the stack
test-integration: compose-up
	@trap 'docker compose -f $(COMPOSE_FILE) down -v' EXIT; \
	cd backend && \
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' TEST_REDIS_ADDR='$(TEST_REDIS_ADDR)' go run ./cmd/migrate migrate && \
	TEST_DATABASE_URL='$(TEST_DATABASE_URL)' TEST_REDIS_ADDR='$(TEST_REDIS_ADDR)' go test -race ./...

## migrate: apply migrations to the Compose test stack
migrate: compose-up
	cd backend && TEST_DATABASE_URL='$(TEST_DATABASE_URL)' go run ./cmd/migrate migrate

## build: compile all Go binaries
build:
	cd backend && go build ./...

## lint: gofmt check + go vet + web lint
lint:
	@out="$$(cd backend && gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	cd backend && go vet ./...
	cd web && pnpm lint
