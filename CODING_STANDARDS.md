# Coding standards

Reviewer-facing rules that tooling does not enforce. Each entry is a judgement
call checked during code review; deterministic rules belong in the linters/CI
instead.

## UI

- **List actions are icon buttons.** Row-level actions in a list render as
  icon-only buttons with a `Tooltip` and a Chinese `aria-label` (danger actions
  use `danger-soft` and sit rightmost); no text action buttons in tables. See
  `docs/architecture/console-ia.md` §7「列表交互约定」.
- **List filters are capsules.** Search uses the `SearchField`-based search
  capsule (debounced 300ms, `router.replace`, Enter/clear immediate, no search
  button); filters use the `Dropdown`-based filter capsule (funnel icon,
  "name：value" when active) plus a "清除筛选" button when any filter is set
  (`router.push`). Prefer `@heroui/react` components over hand-rolled controls.
- **List pages follow the shared list conventions.** Tables sit directly under
  the page/filter row without a `TitledCard` frame, list pages use
  `PageContainer width="wide"`, console lists paginate 20 rows per page with
  the HeroUI `Pagination` primitive (`components/ui/Pagination`, page numbers
  derived from the cursor trail), and list search uses the server-side `q`
  parameter via the search capsule. See `docs/architecture/console-ia.md`
  §7「列表交互约定」.
- **Date and time fields use HeroUI pickers.** Use `DateTimeField` (HeroUI
  `DatePicker`) or `DateRangeField` (HeroUI `DateRangePicker`), never native
  `<input type="date|time|datetime-local|month|week">`
  (`web/src/lib/app-conventions.test.ts` guards this).
- **Theme-aware colours only.** Style with the semantic tokens
  (`bg-surface`, `text-foreground`, `text-muted`, `border-separator`, ...) so
  both light and dark themes work; charts use the `--chart-*` CSS variables,
  never hard-coded hex values.

## Tests

- **Platform-neutral computed-style assertions.** Playwright E2E runs on macOS
  locally and Linux (`ubuntu-latest`) in CI. Assert computed styles after
  normalising OS-dependent values (for example the font stack's
  `BlinkMacSystemFont` vs `system-ui` slot — see `web/e2e/helpers.ts`) rather
  than one platform's exact output.
