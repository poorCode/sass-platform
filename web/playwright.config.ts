import path from "node:path";
import { defineConfig } from "@playwright/test";

/**
 * Playwright config (desktop 1440×900 + mobile 390×844, Chromium only).
 *
 * E2E runs against the real console-api + PG/Redis (docs/operations/testing-strategy.md
 * §5.2/§6): `scripts/e2e-backend.mjs` starts the API harness (seeding
 * `web/.e2e/seed.json` through the test-only `console-api seed` subcommand),
 * then Next.js is built and started with `CONSOLE_API_URL` pointing at it.
 * `PLAYWRIGHT_PORT` selects a non-default web port so concurrent local runs
 * do not clash; the API ports are derived from it (10000 + port for
 * console-api, 10001 + port for ops-api) unless `E2E_CONSOLE_API_PORT` /
 * `E2E_OPS_API_PORT` are set. The E2E database name is derived from the port
 * too (sass_platform_e2e_<port>) so concurrent runs never share a database.
 */
const PORT = Number(process.env.PLAYWRIGHT_PORT ?? 3100);
const baseURL = `http://127.0.0.1:${PORT}`;
const CONSOLE_API_PORT = Number(
  process.env.E2E_CONSOLE_API_PORT ?? (process.env.PLAYWRIGHT_PORT ? 10000 + PORT : 8081),
);
const CONSOLE_API_URL = `http://127.0.0.1:${CONSOLE_API_PORT}`;
const OPS_API_PORT = Number(
  process.env.E2E_OPS_API_PORT ?? (process.env.PLAYWRIGHT_PORT ? 10001 + PORT : 8082),
);
const OPS_API_URL = `http://127.0.0.1:${OPS_API_PORT}`;
const SEED_FILE = process.env.E2E_SEED_FILE ?? path.join(__dirname, ".e2e", "seed.json");

export default defineConfig({
  testDir: "./e2e",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  reporter: [["list"]],
  outputDir: "test-results",
  use: {
    baseURL,
    trace: "on-first-retry",
  },
  projects: [
    {
      name: "desktop",
      use: {
        browserName: "chromium",
        viewport: { width: 1440, height: 900 },
      },
    },
    {
      name: "mobile",
      use: {
        browserName: "chromium",
        viewport: { width: 390, height: 844 },
        isMobile: true,
        hasTouch: true,
      },
    },
  ],
  // webServer entries start in order: the backend harness first (seeding the
  // E2E database and exposing /healthz), then the built Next.js app.
  webServer: [
    {
      command: "node scripts/e2e-backend.mjs",
      url: `${CONSOLE_API_URL}/healthz`,
      // Always start a fresh harness so the seed file and the running API
      // belong to the same run (a stale server would serve a different suffix).
      reuseExistingServer: false,
      timeout: 180_000,
      stdout: "ignore",
      stderr: "pipe",
      // Let the harness run its shutdown path (stop the APIs, then
      // `console-api drop-e2e-db` to remove the per-run E2E database).
      // Without this Playwright SIGKILLs the process group.
      gracefulShutdown: { signal: "SIGTERM", timeout: 5_000 },
      env: {
        PLAYWRIGHT_PORT: String(PORT),
        E2E_CONSOLE_API_PORT: String(CONSOLE_API_PORT),
        E2E_OPS_API_PORT: String(OPS_API_PORT),
        E2E_SEED_FILE: SEED_FILE,
      },
    },
    {
      command: `pnpm build && pnpm exec next start -p ${PORT} -H 127.0.0.1`,
      url: baseURL,
      reuseExistingServer: !process.env.CI,
      timeout: 180_000,
      stdout: "ignore",
      stderr: "pipe",
      env: {
        CONSOLE_API_URL,
        OPS_API_URL,
      },
    },
  ],
});
