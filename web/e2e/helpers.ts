import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";

// E2E runs on macOS locally and Linux (ubuntu-latest) in CI. Computed-style
// assertions must be platform-neutral: normalise OS-dependent values (e.g. the
// font stack's `BlinkMacSystemFont` vs `system-ui` slot) instead of asserting
// one platform's exact output. See CODING_STANDARDS.md.

/** Desktop layout is ≥768px (Tailwind `md`), matching the app breakpoint. */
export const isDesktop = ({ viewport }: { viewport: { width: number } | null }) =>
  (viewport?.width ?? 1440) >= 768;

/**
 * Composite an element's (possibly oklab/alpha) background over a base colour
 * and return the painted sRGB channels plus the raw computed background.
 */
export async function tint(
  locator: Locator,
  base: [number, number, number] = [255, 255, 255],
) {
  return locator.evaluate((el, base) => {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = `rgb(${base[0]}, ${base[1]}, ${base[2]})`;
    ctx.fillRect(0, 0, 1, 1);
    ctx.fillStyle = getComputedStyle(el).backgroundColor;
    ctx.fillRect(0, 0, 1, 1);
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
    const raw = getComputedStyle(el).backgroundColor;
    return { r, g, b, a, raw };
  }, base);
}

/** Seeded E2E fixture shape written by `console-api seed` (scripts/e2e-backend.mjs). */
export type SeedIdentity = {
  id: string;
  email: string;
  password: string;
  role: string;
};

export type SeedInvitation = {
  id: string;
  token: string;
  link: string;
  email: string;
  role: string;
  status: string;
  user?: SeedIdentity;
};

export type SeedResult = {
  suffix: string;
  site_origin: string;
  org_id: string;
  org_name: string;
  other_org_id: string;
  other_org_name: string;
  owner: SeedIdentity;
  admin: SeedIdentity;
  developer: SeedIdentity;
  viewer: SeedIdentity;
  reset_user: SeedIdentity;
  switcher: SeedIdentity;
  project: { id: string; name: string; status: string };
  second_project: { id: string; name: string; status: string };
  archived_project: { id: string; name: string; status: string };
  api_key: { id: string; name: string; plaintext: string; last4: string };
  invitations: {
    new_account: SeedInvitation[];
    existing_account: SeedInvitation[];
    expired: SeedInvitation;
    revoked: SeedInvitation;
    accepted: SeedInvitation;
  };
  reset_tokens: {
    valid: string[];
    expired: string;
    used: string;
    new_password: string;
  };
  /** Seeded ops backoffice account (ops_users) for the `(ops)` E2E flows. */
  ops_admin: SeedIdentity;
  /** Per-(viewport, retry) tenant users targeted by ops disable/reset specs. */
  ops_users: SeedIdentity[];
  /** Per-(viewport, retry) ops-only Organizations and their active Projects. */
  ops_orgs: { id: string; name: string; status: string }[];
  ops_projects: { id: string; name: string; status: string }[];
  login_lock_email: string;
  request_ids: string[];
  error_request_ids: string[];
  disabled_key?: { id: string; name: string; plaintext: string; last4: string };
  revoked_key?: { id: string; name: string; plaintext: string; last4: string };
  console_orgs: {
    id: string;
    name: string;
    owner: SeedIdentity;
    member: SeedIdentity;
    project: { id: string; name: string; status: string };
    empty_project: { id: string; name: string; status: string };
    api_key: { id: string; name: string; plaintext: string; last4: string };
    fresh_org_id: string;
    fresh_org_name: string;
    fresh_owner: SeedIdentity;
    switcher: SeedIdentity;
    alt_org_id: string;
    alt_org_name: string;
  }[];
  recent_request_ids: string[];
  recent_error_request_ids: string[];
  detail_request_id: string;
  estimated_request_id: string;
  error_detail_request_id: string;
  unknown_request_id: string;
};

let cachedSeed: SeedResult | null = null;

/**
 * Loads the deterministic fixtures seeded for this E2E run by
 * `scripts/e2e-backend.mjs` (`web/.e2e/seed.json`, overridable with
 * `E2E_SEED_FILE`).
 */
export function loadSeed(): SeedResult {
  if (cachedSeed) return cachedSeed;
  const file = process.env.E2E_SEED_FILE ?? path.join(__dirname, "..", ".e2e", "seed.json");
  cachedSeed = JSON.parse(readFileSync(file, "utf8")) as SeedResult;
  return cachedSeed;
}

/**
 * Picks a one-time invitation/reset-token slot for a consuming test. Mutable
 * flows consume their token, and Playwright runs every test in two projects
 * (desktop + mobile, 3 attempts each with CI retries), so the seed reserves
 * `SlotsPerTest = 6` tokens per test (`testIndex` 0, 1, 2, ...) — the block
 * layout is `testIndex * 6 + projectIndex * 3 + retry`.
 */
export function oneTimeSlot<T>(
  slots: readonly T[],
  testInfo: { retry: number; project: { name: string } },
  testIndex = 0,
): T {
  const project = testInfo.project.name === "mobile" ? 1 : 0;
  const index = Math.min(testIndex * 6 + project * 3 + testInfo.retry, slots.length - 1);
  return slots[index];
}

/** Logs in through the real `/login` form (docs/operations/testing-strategy.md §6). */
export async function login(page: Page, credentials: { email: string; password: string }) {
  await page.goto("/login");
  await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
  await page.getByLabel("邮箱", { exact: true }).fill(credentials.email);
  await page.getByLabel("密码", { exact: true }).fill(credentials.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page).toHaveURL(/\/$|\/\?/);
  await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
}

/** Logs in through the real `/ops/login` form. */
export async function loginOps(page: Page, credentials: { email: string; password: string }) {
  await page.goto("/ops/login");
  await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
  await page.getByLabel("邮箱", { exact: true }).fill(credentials.email);
  await page.getByLabel("密码", { exact: true }).fill(credentials.password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await expect(page).toHaveURL(/\/ops(\/models)?(\?.*)?$/);
  await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "模型", exact: true })).toBeVisible();
}

/** Logs in as the seeded ops admin. */
export async function loginAsOpsAdmin(page: Page) {
  await loginOps(page, loadSeed().ops_admin);
}

/** Logs in as the seeded Organization Owner. */
export async function loginAsOwner(page: Page) {
  await login(page, loadSeed().owner);
}

/**
 * Opens a HeroUI Select by clicking its trigger and waiting for `option` to
 * become visible. A page that just navigated may not have hydrated yet: the
 * first click can land before React's handlers are attached and be swallowed,
 * leaving the popover closed. Retry the click until the option is visible.
 * Use `selectOption` when the test should also pick the option.
 */
export async function openSelect(trigger: Locator, option: Locator) {
  await expect(async () => {
    if (!(await option.first().isVisible().catch(() => false))) {
      await trigger.click({ timeout: 1_000 });
    }
    await expect(option.first()).toBeVisible({ timeout: 700 });
  }).toPass({ timeout: 10_000 });
}

/**
 * Picks an option from a HeroUI Select: opens the popover if needed, clicks
 * the option and waits for it to close. Retried as a unit because two races
 * can swallow the gesture on slow machines: a click landing before React has
 * hydrated (the popover never opens) and a client-side navigation re-render
 * detaching the popover right after it opened.
 */
export async function selectOption(trigger: Locator, option: Locator) {
  await expect(async () => {
    if (!(await option.first().isVisible().catch(() => false))) {
      await trigger.click({ timeout: 1_000 });
    }
    await expect(option.first()).toBeVisible({ timeout: 700 });
    await option.first().click({ timeout: 1_000 });
    await expect(option.first()).toBeHidden({ timeout: 1_500 });
  }).toPass({ timeout: 10_000 });
}

/**
 * Picks an option from a filter capsule (HeroUI `Dropdown` with
 * `selectionMode="single"`): opens the menu if needed, clicks the
 * `menuitemradio` option and waits for the menu to close. Same retry shape as
 * `selectOption` — hydration and navigation races can swallow a click.
 */
export async function selectCapsuleOption(
  trigger: Locator,
  option: Locator,
) {
  await expect(async () => {
    if (!(await option.first().isVisible().catch(() => false))) {
      await trigger.click({ timeout: 1_000 });
    }
    await expect(option.first()).toBeVisible({ timeout: 700 });
    await option.first().click({ timeout: 1_000 });
    await expect(option.first()).toBeHidden({ timeout: 1_500 });
  }).toPass({ timeout: 10_000 });
}

/**
 * Waits until success toasts have auto-dismissed: on mobile their bottom-end
 * placement can overlap dialog footer buttons and intercept the click. HeroUI
 * pauses a toast's countdown while it is hovered or focused, so park the
 * pointer and blur first (the last click often lands where the toast appears).
 */
export async function waitForToastsGone(page: Page) {
  await page.mouse.move(1, 1);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur?.());
  await expect(page.locator("[data-slot='toast']")).toHaveCount(0, { timeout: 15_000 });
}

/**
 * Logs in as the seeded Owner and navigates to `path` (each Playwright test
 * starts with a fresh context, so the session cookie must be established
 * through the login flow first).
 */
export async function gotoAuthenticated(page: Page, path: string) {
  await loginAsOwner(page);
  if (path !== "/") {
    await page.goto(path);
  }
}
