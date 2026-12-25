# Coding standards

Reviewer-facing rules that tooling does not enforce. Each entry is a judgement
call checked during code review; deterministic rules belong in the linters/CI
instead.

## Tests

- **Platform-neutral computed-style assertions.** Playwright E2E runs on macOS
  locally and Linux (`ubuntu-latest`) in CI. Assert computed styles after
  normalising OS-dependent values (for example the font stack's
  `BlinkMacSystemFont` vs `system-ui` slot — see `web/e2e/helpers.ts`) rather
  than one platform's exact output.
