# web

Next.js 16.5 App Router console, copied from `heroui-template@44ca0a1`
(`feat/template-core`) with the Sample Page composition and `/example` route
removed (IMP-01 / T-WEB-07).

- Route Config (`src/lib/routes.tsx`) is the single source of navigation; the
  template shell (`components/shell`), Primitives (`components/ui`), Chart
  Primitives (`components/charts`) and layout constants (`src/lib/layout.ts`)
  are retained.
- UI copy is Chinese only; light theme only (`data-theme="light"`).
  Document title template is `%s · 模型开放平台`.
- `src/lib/template-cleanup.test.ts` guards against reintroducing references to
  the removed template sample assets.

Commands (run in `web/`): `pnpm install --frozen-lockfile`, `pnpm lint`,
`pnpm exec next typegen && pnpm typecheck`, `pnpm test`, `pnpm build`,
`pnpm test:e2e`. E2E needs Chromium once: `pnpm exec playwright install chromium`
(or `make test-web-e2e` from the repo root, which installs it if missing).
