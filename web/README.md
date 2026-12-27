# web

Next.js 16.5 App Router console, copied from `heroui-template@44ca0a1`
(`feat/template-core`) with the Sample Page composition and `/example` route
removed (IMP-01 / T-WEB-07).

- Route Config (`src/lib/routes.tsx`) is the single source of navigation: the
  eight `(app)` routes (概览, API Key 管理, 用量查询, 调用记录, 项目, 成员与组织,
  个人额度, 模型价格) plus the footer group (接入文档 link + 退出登录 action). The shell
  (`components/shell`), Primitives (`components/ui`), Chart Primitives
  (`components/charts`) and layout constants (`src/lib/layout.ts`) are retained.
- UI copy is Chinese only; light + dark theme via `next-themes` (`class` +
  `data-theme` on `<html>`, default `system`, persisted in `localStorage`;
  `ThemeToggle` in `AppHeader` / `OpsTopBar`; tokens in `src/app/globals.css`
  light and `.dark` blocks, charts read `--chart-*` CSS variables).
  Document title template is `%s · 模型开放平台`.
- `src/lib/template-cleanup.test.ts` guards against reintroducing references to
  the removed template sample assets; `src/lib/app-conventions.test.ts` guards
  the two App Router conventions below (`instant = false` on every `page.tsx`;
  no native `<input type="date|time|datetime-local">`).

## Architecture (IMP-13)

- **BFF rewrites** (`next.config.ts`): `/console/api/:path*` →
  `CONSOLE_API_URL` (default `http://127.0.0.1:8081`), `/ops/api/:path*` →
  `OPS_API_URL` (default `http://127.0.0.1:8082`). The browser only talks to
  the Next.js origin (ADR-0016).
- **Server Components** fetch via `src/lib/session.ts` (`serverApiFetch`):
  forwards the incoming Cookie header, sends a generated `x-request-id`, and
  calls `console-api` directly at `CONSOLE_API_URL`. `(app)/layout.tsx` calls
  `GET /session` and redirects to `/login` on 401 (`requireSession`).
- **Instant-navigation opt-out**: `cacheComponents: true` validates every page
  segment in dev, and a layout's `export const instant = false` does not cover
  child pages (Next 16 semantics; the validation is dev-only, `next build`
  stays green). Every request-time `page.tsx` therefore exports
  `export const instant = false;` itself — add it to any new page
  (`src/lib/app-conventions.test.ts` enforces this). `docs/architecture/console-ia.md` §4
  has the data-fetching model.
- **Client Components** use `src/lib/api.ts` `requestJson` (same-origin
  `/console/api/*` relative URLs, JSON envelope → `ApiError`) and send
  `X-CSRF-Token` from `SessionProvider` (`components/session/SessionProvider.tsx`)
  on writes.
- **Error envelope**: `src/lib/errors.ts` (`parseErrorEnvelope`, `ApiError`,
  `userFacingError`); pure formatters/query builders live in `src/lib/format.ts`
  and `src/lib/query.ts` (Vitest, T-WEB-01).
- **Route groups**: `(auth)` (`/login`, `/invite/[token]`, `/reset/[token]`)
  without AppShell; `(app)` with `AppShell` (Sidebar User Block with org
  dropdown; AppHeader Project selector on `/keys`, `/usage`, `/logs` writing
  `?project=`).
- **Client error reporting**: `src/app/error.tsx` + `ClientErrorReporter`
  (`window.onerror` / `unhandledrejection`) → dedupe → `POST /console/api/client-errors`,
  silent on failure.
- **New UI primitives** in `src/components/ui`: `Modal`, `AlertDialog`, `Toast`,
  `Tooltip`, `Pagination` (HeroUI `Pagination` numbered pages with 上一页 / 下一页,
  client `onPageChange` or server `pageHrefs`), `ThemeToggle`, `EmptyState`,
  `Skeleton`, `Spinner`,
  `CopyButton`, `CodeBlock`, `FormField`, `RowActionButtons` (icon-only row
  actions with Tooltip), `SearchCapsule` (debounced/Enter HeroUI `SearchField`),
  `FilterCapsule` (HeroUI `Dropdown` single-select menu), `TimeRangeCapsule`
  (presets + custom range), `DateRangeField` (HeroUI `DateRangePicker`),
  `DateTimeField` (HeroUI `DatePicker`, Key expiry), `ClearFiltersButton`
  (docs/architecture/console-ia.md §7「列表交互约定」).

## Commands

Run in `web/`: `pnpm install --frozen-lockfile`, `pnpm lint`,
`pnpm exec next typegen && pnpm typecheck`, `pnpm test`, `pnpm build`,
`pnpm test:e2e`.

## Ops console `(ops)` (`/ops/*`, IMP-16)

The minimal internal ops backoffice lives in `src/app/(ops)/ops/`
(`docs/architecture/ops-console.md` §5, ADR-0020): its own layout (brand +
primary nav + current ops user + logout, no tenant AppShell), Server Component
fetching through `lib/opsSession.ts` (forwards cookies, generates
`x-request-id`, 401 → redirect `/ops/login`), Client Component writes via
`lib/opsApi.ts` (`X-CSRF-Token` from the ops session provider; 401 → redirect
`/ops/login`), URL query driven filters/cursor pagination, Chinese only / light
only. Pages: `/ops/login`, `/ops` (redirects to `/ops/models`), `/ops/models`,
`/ops/models/new`, `/ops/models/[id]`, `/ops/orgs`, `/ops/orgs/[id]`,
`/ops/users`. Pure helpers (status labels/tones, legal model transitions, form
validation, error copy) are in `src/lib/opsModel.ts`; shared pieces in
`src/components/ops/`.

### Host restriction (`OPS_ALLOWED_HOSTS`)

`/ops` and `/ops/api/*` are served only on the internal ops host
(`docs/operations/deployment.md` §9): `src/proxy.ts` (Next 16 proxy, formerly
middleware) runs before the `/ops/api` rewrite and returns 404 for any other
host. The allowed host list is the comma-separated `OPS_ALLOWED_HOSTS` env var
(`src/lib/opsHost.ts`). The Helm web Deployment sets it to
`domains.ops` for staging/prod; when unset (local dev, Vitest, E2E — console
and ops share `127.0.0.1:3000`) all hosts are allowed.

### Support entry (`SUPPORT_EMAIL` / `SUPPORT_LINK`)

`(app)/layout.tsx` reads `SUPPORT_EMAIL` / `SUPPORT_LINK` (Helm web Deployment;
`docs/operations/observability.md` §7.4) via `src/lib/support.ts` and passes
`support` through `AppShell` to the Sidebar footer, which renders 「需要帮助？」
as a `mailto:` link with a pre-filled subject (or the support page link). The
entry is hidden when both variables are unset (local dev, Vitest, E2E).

## E2E (real console-api + ops-api + PostgreSQL + Redis)

`pnpm test:e2e` runs Playwright (desktop 1440×900 + mobile 390×844, Chromium)
against the real `console-api`, `ops-api` and the shared compose test stack
(`backend/docker-compose.test.yml`, PG 15432 / Redis 16379 — it is started
automatically if not reachable). Playwright's `webServer` starts two processes
in order:

1. `scripts/e2e-backend.mjs` — builds `backend/console-api` and
   `backend/ops-api` into `.e2e/` when stale, seeds a dedicated E2E database
   through the test-only `console-api seed` subcommand (idempotent per run
   suffix; result JSON in `web/.e2e/seed.json`; includes the seeded ops admin
   and per-(viewport, retry) ops target users/orgs/projects), then starts
   console-api on port `10000 + PLAYWRIGHT_PORT` (or `E2E_CONSOLE_API_PORT`)
   and ops-api on `10001 + PLAYWRIGHT_PORT` (or `E2E_OPS_API_PORT`) with
   `SITE_ORIGIN` = the Next origin.
2. `pnpm build && pnpm exec next start` on `PLAYWRIGHT_PORT` (default 3100)
   with `CONSOLE_API_URL` and `OPS_API_URL` pointing at the harness APIs.

For concurrent local runs use a separate port, e.g.
`PLAYWRIGHT_PORT=3200 pnpm test:e2e` (the API ports follow to 13200/13201 and
the E2E database becomes `sass_platform_e2e_3200`, so concurrent runs never
share a database; the default port keeps `sass_platform_e2e_v1`). Run it this
way whenever the local dev backend is up on 8081/8082 (`pnpm dev` + the Go
services): the default E2E harness binds those same ports and fails with
`8081 already used`. Specs that consume one-time tokens (invite accept,
password reset, ops org creation) or mutate accounts pick per-(project, retry)
slots from the seeded fixture. `make test-web-e2e` wraps the same run.

- Long serial flows (several dialogs + navigations) run close to Playwright's
  default 30s test timeout in the mobile project; call `test.slow()` at the
  start of the test when adding to one.
- Ad-hoc Playwright verification scripts must live under `web/` (resolve
  `@playwright/test` from `web/node_modules`) and be deleted afterwards;
  scripts in `/tmp` cannot import the package.
