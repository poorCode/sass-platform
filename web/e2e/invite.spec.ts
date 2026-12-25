import { test, expect } from "@playwright/test";
import type { Page } from "@playwright/test";
import { loadSeed, oneTimeSlot } from "./helpers";

/** The form's inline Alert (excludes Next.js's route announcer role="alert"). */
function formAlert(page: Page) {
  return page.locator("[data-slot='alert-root']");
}

/**
 * T-WEB-02: invitation acceptance (docs/architecture/console-ia.md §5.8):
 * - token validation / expired / revoked status views;
 * - new account: set password -> account created, logged in, lands on `/`;
 * - existing account: must log in first, then the invite is accepted on return.
 *
 * One-time tokens are consumed, and each spec runs in both the desktop and
 * mobile projects (plus up to 2 CI retries), so the seed provides 6 slots per
 * flow and each test picks its (project, retry) slot.
 */
test.describe("invite acceptance", () => {
  test("new account: shows invite details, sets a password and lands on the overview", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const slot = oneTimeSlot(seed.invitations.new_account, testInfo, 0);
    await page.goto(`/invite/${slot.token}`);
    await expect(page).toHaveTitle("接受邀请 · 模型开放平台");
    await expect(page.getByRole("heading", { name: "接受邀请" })).toBeVisible();
    await expect(page.getByRole("definition").filter({ hasText: seed.org_name })).toBeVisible();
    await expect(page.getByText("开发者", { exact: true })).toBeVisible();
    await expect(page.getByText(slot.email, { exact: true })).toBeVisible();
    // The inviter is the seeded Owner, resolved to their email.
    await expect(page.getByText(seed.owner.email, { exact: true })).toBeVisible();

    // Client-side checks: mismatch is rejected without consuming the token.
    await page.getByLabel("设置密码", { exact: true }).fill("a-long-enough-password-1");
    await page.getByLabel("确认密码", { exact: true }).fill("different-password-2222");
    await page.getByRole("button", { name: "创建账号并加入" }).click();
    await expect(formAlert(page)).toContainText("两次输入的密码不一致");

    await page.getByLabel("设置密码", { exact: true }).fill("Invite-Password-2026!");
    await page.getByLabel("确认密码", { exact: true }).fill("Invite-Password-2026!");
    await page.getByRole("button", { name: "创建账号并加入" }).click();

    await expect(page).toHaveURL(/\/$|\/\?/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
    // Session now belongs to the new user in the joined org.
    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    if (await sidebar.isVisible()) {
      await expect(sidebar.getByText(slot.email, { exact: true })).toBeVisible();
    }
  });

  test("invalid, expired, revoked and accepted tokens render read-only status views", async ({
    page,
  }) => {
    const seed = loadSeed();
    const cases = [
      { token: "unknown-invite-token", title: "邀请链接无效" },
      { token: seed.invitations.expired.token, title: "邀请已过期" },
      { token: seed.invitations.revoked.token, title: "邀请已被撤销" },
      { token: seed.invitations.accepted.token, title: "邀请已被接受" },
    ];
    for (const { token, title } of cases) {
      await page.goto(`/invite/${token}`);
      await expect(formAlert(page)).toContainText(title);
      await expect(page.getByLabel("设置密码", { exact: true })).toHaveCount(0);
      await expect(page.getByRole("button", { name: "创建账号并加入" })).toHaveCount(0);
    }
  });

  test("existing account: prompts login, then accepts on return and switches org", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const slot = oneTimeSlot(seed.invitations.existing_account, testInfo, 0);
    const invitee = slot.user!;

    await page.goto(`/invite/${slot.token}`);
    await expect(page.getByRole("heading", { name: "接受邀请" })).toBeVisible();
    await expect(formAlert(page)).toContainText("该邮箱已有账号");
    await expect(page.getByText(invitee.email, { exact: true })).toBeVisible();
    await expect(page.getByLabel("设置密码", { exact: true })).toHaveCount(0);

    // Follow the login link, which carries ?next=/invite/<token>.
    await page.getByRole("button", { name: "登录后接受邀请" }).click();
    await expect(page).toHaveURL(/\/login\?next=/);
    await page.getByLabel("邮箱", { exact: true }).fill(invitee.email);
    await page.getByLabel("密码", { exact: true }).fill(invitee.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();

    // Back on the invite page the invitation is accepted automatically and
    // the client redirects to the overview.
    await expect(page).toHaveURL(/\/$|\/\?/, { timeout: 10_000 });
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");

    // The session now acts in the invited Organization with the admin role.
    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    if (await sidebar.isVisible()) {
      await expect(sidebar.getByText(seed.org_name, { exact: true })).toBeVisible();
      await expect(sidebar.getByText("管理员", { exact: true })).toBeVisible();
    } else {
      await page.getByRole("button", { name: "打开导航" }).click();
      const dialog = page.getByRole("dialog", { name: "导航" });
      await expect(dialog.getByText(seed.org_name, { exact: true })).toBeVisible();
      await expect(dialog.getByText("管理员", { exact: true })).toBeVisible();
    }
  });

  test("already logged in as the invited account accepts directly", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const slot = oneTimeSlot(seed.invitations.existing_account, testInfo, 1);
    const invitee = slot.user!;

    // Log in as the existing account first.
    await page.goto("/login");
    await page.getByLabel("邮箱", { exact: true }).fill(invitee.email);
    await page.getByLabel("密码", { exact: true }).fill(invitee.password);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await expect(page).toHaveURL(/\/$|\/\?/);

    await page.goto(`/invite/${slot.token}`);
    // Auto-accept redirects to the overview once the invitation is accepted.
    await expect(page).toHaveURL(/\/$|\/\?/, { timeout: 10_000 });
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });
});
