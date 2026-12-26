## Agent skills

### Issue tracker

GitHub issues in `poorCode/sass-platform`, managed with the `gh` CLI. See `docs/agents/issue-tracker.md`.

### Triage labels

The five canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context (`GLOSSARY.md` + `docs/adr/` at the repo root). See `docs/agents/domain.md`.

### Implementation & acceptance

- Ticket order, scope and acceptance per IMP-01..19: `docs/implementation-plan.md`.
- `T-*` acceptance IDs and the CI gates every ticket's 验收 cites: `docs/operations/testing-strategy.md`.

### Repo map

- Backend packages, shared libraries and services: `backend/README.md`.
- Web console routes, BFF/session plumbing, E2E harness: `web/README.md`.
- Coverage gate package list (single source of truth): `scripts/ci/coverage-packages.txt`.

## Fresh checkout

Run `make bootstrap` once to initialise the `.ai-context/*` submodules (they are empty until then).

## go-zero

@.ai-context/go-zero/00-instructions.md

For detailed go-zero references, read `.ai-context/zero-skills/SKILL.md` and the
relevant reference files when needed. Preserve this project's existing conventions.

Toolchain versions: Go 1.26.12 (`toolchain go1.26.12`), goctl v1.11.0, go-zero v1.11.0 —
this overrides the 1.9.2 / Go 1.26.3 baseline in the submodule docs (see ADR-0018).
