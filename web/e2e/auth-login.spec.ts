import { test, expect } from "@playwright/test";
import type { Page } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed, loginAsOwner, oneTimeSlot } from "./helpers";

/** The form's inline Alert (excludes Next.js's route announcer role="alert"). */
function formAlert(page: Page) {
  return page.locator("[data-slot='alert-root']");
}

/**
 * T-WEB-02: login flow (docs/architecture/console-ia.md §5.8):
 * - unified credential error copy "邮箱或密码错误";
 * - 429 too_many_attempts with a Retry-After countdown;
 * - already logged-in visitors are redirected from /login to /;
 * - no "forgot password" entry.
 */
test.describe("login page", () => {
  test("shows the login card with email + password and no forgot-password entry", async ({
    page,
  }) => {
    await page.goto("/login");
    await expect(page).toHaveTitle("登录 · 模型开放平台");
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
    await expect(page.getByLabel("邮箱")).toBeVisible();
    await expect(page.getByLabel("密码")).toHaveAttribute("type", "password");
    // No "forgot password" link/button anywhere (#8: v1 has no self-service reset).
    await expect(page.getByRole("link", { name: /忘记密码|forgot/i })).toHaveCount(0);
    await expect(page.getByRole("button", { name: /忘记密码|forgot/i })).toHaveCount(0);
  });

  test("shows unified credential error copy for wrong password and unknown email", async ({
    page,
  }) => {
    const seed = loadSeed();
    for (const credentials of [
      { email: seed.owner.email, password: "definitely-wrong-password-1" },
      { email: `nobody-${seed.suffix}@example.com`, password: "definitely-wrong-password-1" },
    ]) {
      await page.goto("/login");
      await page.getByLabel("邮箱", { exact: true }).fill(credentials.email);
      await page.getByLabel("密码", { exact: true }).fill(credentials.password);
      await page.getByRole("button", { name: "登录", exact: true }).click();
      const alert = formAlert(page);
      await expect(alert).toBeVisible();
      await expect(alert).toContainText("邮箱或密码错误");
      await expect(page).toHaveURL(/\/login/);
    }
  });

  test("logs in with the seeded owner and lands on the overview", async ({ page }) => {
    await loginAsOwner(page);
    await expect(page).toHaveURL(/\/$|\/\?/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });

  test("already logged-in visitors are redirected from /login to /", async ({ page }) => {
    await loginAsOwner(page);
    await page.goto("/login");
    await expect(page).toHaveURL(/\/$|\/\?/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });

  test("429 too_many_attempts shows a Retry-After countdown and disables submit", async ({
    page,
  }) => {
    // The seeded lock account has no membership, so its failed attempts are
    // counted per (email, IP) deterministically; 10 failures hit the limit.
    const seed = loadSeed();
    await page.goto("/login");
    // The lock counter is per (email, IP): the sibling project's run may have
    // already tripped it, so stop as soon as the form locks (button disabled).
    for (let i = 0; i < 10; i++) {
      const submit = page.getByRole("button", { name: "登录", exact: true });
      if ((await submit.count()) === 0 || !(await submit.isEnabled())) break;
      await page.getByLabel("邮箱", { exact: true }).fill(seed.login_lock_email);
      await page.getByLabel("密码", { exact: true }).fill("wrong-password-attempt");
      await submit.click();
      await expect(formAlert(page)).toBeVisible();
    }
    // If ten failures only locked on the next attempt, trigger it once.
    const loginButton = page.getByRole("button", { name: "登录", exact: true });
    if ((await loginButton.count()) > 0 && (await loginButton.isEnabled())) {
      await page.getByLabel("密码", { exact: true }).fill("wrong-password-attempt");
      await loginButton.click();
    }
    const alert = formAlert(page);
    await expect(alert).toContainText(/尝试次数过多/);
    await expect(alert).toContainText(/秒后可重试/);
    await expect(page.getByRole("button", { name: /请等待 \d+ 秒/ })).toBeDisabled();

    // The countdown decrements (Retry-After ~900s, clearly ticking down).
    const first = await alert.innerText();
    const firstSeconds = Number(first.match(/(\d+) 秒后可重试/)?.[1] ?? "0");
    expect(firstSeconds).toBeGreaterThan(0);
    await expect
      .poll(async () => {
        const text = await alert.innerText();
        return Number(text.match(/(\d+) 秒后可重试/)?.[1] ?? firstSeconds);
      }, { timeout: 3000 })
      .toBeLessThan(firstSeconds);
  });
});

test.describe("reset password page", () => {
  test("shows the invalid/expired state for unknown, expired and used tokens", async ({
    page,
  }) => {
    const seed = loadSeed();
    for (const token of ["unknown-reset-token", seed.reset_tokens.expired, seed.reset_tokens.used]) {
      await page.goto(`/reset/${token}`);
      await expect(page).toHaveTitle("重置密码 · 模型开放平台");
      await expect(formAlert(page)).toContainText("重置链接无效或已过期");
      await expect(page.getByLabel("新密码", { exact: true })).toHaveCount(0);
    }
  });

  test("valid token sets a new password and lands on /login", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const token = oneTimeSlot(seed.reset_tokens.valid, testInfo, 0);

    await page.goto(`/reset/${token}`);
    await expect(page.getByLabel("新密码", { exact: true })).toBeVisible();
    await page.getByLabel("新密码", { exact: true }).fill(seed.reset_tokens.new_password);
    await page.getByLabel("确认新密码", { exact: true }).fill(seed.reset_tokens.new_password);
    await page.getByRole("button", { name: "重置密码", exact: true }).click();

    await expect(page).toHaveURL(/\/login$/);
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();

    // The new password works for the reset user (shared across viewports so
    // concurrent runs converge on the same value).
    await page.getByLabel("邮箱", { exact: true }).fill(seed.reset_user.email);
    await page.getByLabel("密码", { exact: true }).fill(seed.reset_tokens.new_password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await expect(page).toHaveURL(/\/$|\/\?/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });

  test("client-side validation rejects short or mismatched passwords", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const token = oneTimeSlot(seed.reset_tokens.valid, testInfo, 1);
    await page.goto(`/reset/${token}`);
    await page.getByLabel("新密码", { exact: true }).fill("short");
    await page.getByLabel("确认新密码", { exact: true }).fill("short");
    await page.getByRole("button", { name: "重置密码", exact: true }).click();
    await expect(formAlert(page)).toContainText("密码至少需要 12 位");

    await page.getByLabel("新密码", { exact: true }).fill("a-long-enough-password-1");
    await page.getByLabel("确认新密码", { exact: true }).fill("a-different-password-22");
    await page.getByRole("button", { name: "重置密码", exact: true }).click();
    await expect(formAlert(page)).toContainText("两次输入的密码不一致");
  });
});

test.describe("session guard and logout", () => {
  test("unauthenticated visits to (app) routes redirect to /login", async ({ page }) => {
    for (const path of ["/", "/keys", "/usage", "/logs", "/projects", "/members", "/personal", "/docs"]) {
      await page.goto(path);
      await expect(page, path).toHaveURL(/\/login$/);
    }
  });

  test("login returns to an invite link via ?next=", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const slot = oneTimeSlot(seed.invitations.existing_account, testInfo, 2);
    await page.goto(`/login?next=${encodeURIComponent(`/invite/${slot.token}`)}`);
    await page.getByLabel("邮箱", { exact: true }).fill(slot.user!.email);
    await page.getByLabel("密码", { exact: true }).fill(slot.user!.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    // Lands on the invite page, auto-accepts (existing account logged in) and
    // ends on the overview.
    await expect(page).toHaveURL(/\/$|\/\?/, { timeout: 10_000 });
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });

  test("session cookie survives reload and the shell keeps the real user", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/projects");
    const seed = loadSeed();
    await page.reload();
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("项目");
    if (isDesktop({ viewport: page.viewportSize() })) {
      const sidebar = page.getByRole("complementary", { name: "侧边栏" });
      await expect(sidebar.getByText(seed.owner.email, { exact: true })).toBeVisible();
    } else {
      await page.getByRole("button", { name: "打开导航" }).click();
      const dialog = page.getByRole("dialog", { name: "导航" });
      await expect(dialog.getByText(seed.owner.email, { exact: true })).toBeVisible();
    }
  });
});
