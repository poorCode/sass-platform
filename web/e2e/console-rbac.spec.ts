import { test, expect } from "@playwright/test";
import { loadSeed, login, loginAsOpsAdmin, oneTimeSlot, openSelect } from "./helpers";

/**
 * T-WEB-05: RBAC button visibility per role (console-api.md §3, console-ia
 * §5/§7), 403 no-permission card (suspended org), 401 redirect on a client
 * write, and an inline error card with `error.message` + copyable request_id
 * (CSRF failure and conflict). Runs in both viewports.
 */
test.describe("viewer role (read-only)", () => {
  test("hides every write action on /keys, /projects, /members and omits last_login_at", async ({
    page,
  }) => {
    const seed = loadSeed();
    await login(page, seed.viewer);

    // /keys: the main-org key is visible, but no write actions nor events.
    await page.goto("/keys");
    const keyTable = page.getByRole("grid", { name: "API Key 列表" });
    await expect(keyTable).toContainText(seed.api_key.name);
    await expect(page.getByRole("button", { name: "创建 API Key" })).toHaveCount(0);
    for (const action of ["轮换", "禁用", "启用", "重命名", "吊销", "事件"]) {
      await expect(keyTable.getByRole("button", { name: action }), action).toHaveCount(0);
    }

    // /projects: read-only rows, no create button.
    await page.goto("/projects");
    const projectTable = page.getByRole("grid", { name: "项目列表" });
    await expect(projectTable).toContainText(seed.project.name);
    await expect(page.getByRole("button", { name: "新建项目" })).toHaveCount(0);
    for (const action of ["改名", "归档", "恢复", "删除"]) {
      await expect(projectTable.getByRole("button", { name: action }), action).toHaveCount(0);
    }
    await expect(projectTable.getByText("只读").first()).toBeVisible();

    // /members: no invite button, no role Select, no remove, no 最后登录 column,
    // and the org name field is disabled.
    await page.goto("/members");
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable).toContainText(seed.owner.email);
    await expect(page.getByRole("button", { name: "邀请成员" })).toHaveCount(0);
    await expect(membersTable.getByRole("columnheader", { name: "最后登录" })).toHaveCount(0);
    await expect(membersTable.getByRole("button", { name: /^移除$/ })).toHaveCount(0);
    await expect(membersTable.locator("[data-slot='select-trigger']")).toHaveCount(0);
    await expect(page.getByRole("group", { name: "组织" }).getByLabel("组织名称")).toBeDisabled();
    await expect(page.getByRole("group", { name: "组织" }).getByRole("button", { name: "保存名称" })).toHaveCount(0);

    // The API agrees: viewer writes are rejected with 403 forbidden + envelope.
    const csrf = await page.evaluate(async () => {
      const res = await fetch("/console/api/session", { credentials: "same-origin" });
      return ((await res.json()) as { csrf_token: string }).csrf_token;
    });
    const forbidden = await page.evaluate(
      async (token) => {
        const res = await fetch("/console/api/projects", {
          method: "POST",
          credentials: "same-origin",
          headers: {
            "content-type": "application/json",
            "x-csrf-token": token,
            Origin: window.location.origin,
          },
          body: JSON.stringify({ name: "viewer-attempt" }),
        });
        return { status: res.status, body: (await res.json()) as { error: { code: string; request_id: string } } };
      },
      csrf,
    );
    expect(forbidden.status).toBe(403);
    expect(forbidden.body.error.code).toBe("forbidden");
    expect(forbidden.body.error.request_id).toMatch(/^req_/);
  });
});

test.describe("developer role", () => {
  test("can write API keys but not projects, members or invitations", async ({ page }) => {
    const seed = loadSeed();
    await login(page, seed.developer);
    await page.goto("/keys");
    await expect(page.getByRole("button", { name: "创建 API Key" }).first()).toBeVisible();
    const keyRow = page.getByRole("grid", { name: "API Key 列表" }).getByRole("row").filter({ hasText: seed.api_key.name });
    await expect(keyRow.getByRole("button", { name: "轮换" })).toBeVisible();
    await expect(keyRow.getByRole("button", { name: "重命名" })).toBeVisible();
    // Key audit events are Owner/Admin only.
    await expect(keyRow.getByRole("button", { name: "事件" })).toHaveCount(0);

    await page.goto("/projects");
    await expect(page.getByRole("button", { name: "新建项目" })).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "项目列表" }).getByRole("button", { name: "改名" })).toHaveCount(0);

    await page.goto("/members");
    await expect(page.getByRole("button", { name: "邀请成员" })).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "成员列表" }).getByRole("columnheader", { name: "最后登录" })).toHaveCount(0);
  });
});

test.describe("admin role", () => {
  test("sees last_login_at and member management but cannot grant the Owner role", async ({ page }) => {
    const seed = loadSeed();
    // A dedicated main-org Admin (the switcher's default org is changed by
    // the sidebar spec in parallel, so it must not be relied on here).
    await login(page, seed.admin);
    await page.goto("/members");
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable.getByRole("columnheader", { name: "最后登录" })).toBeVisible();
    await expect(page.getByRole("button", { name: "邀请成员" }).first()).toBeVisible();

    // The owner row is not editable by an admin (role text, no Select).
    const ownerRow = membersTable.getByRole("row").filter({ hasText: seed.owner.email });
    await expect(ownerRow.locator("[data-slot='select-trigger']")).toHaveCount(0);
    // Non-owner rows expose a Select without the 所有者 option.
    const viewerRow = membersTable.getByRole("row").filter({ hasText: seed.viewer.email });
    await openSelect(
      viewerRow.locator("[data-slot='select-trigger']"),
      page.getByRole("option", { name: "开发者" }),
    );
    await expect(page.getByRole("option", { name: "开发者" })).toBeVisible();
    await expect(page.getByRole("option", { name: "所有者" })).toHaveCount(0);
    await page.keyboard.press("Escape");

    // Projects are manageable by Admin.
    await page.goto("/projects");
    await expect(page.getByRole("button", { name: "新建项目" })).toBeVisible();
  });
});

test.describe("owner role", () => {
  test("can offer the Owner role in the member role Select", async ({ page }) => {
    const seed = loadSeed();
    await login(page, seed.owner);
    await page.goto("/members");
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    const viewerRow = membersTable.getByRole("row").filter({ hasText: seed.viewer.email });
    await openSelect(
      viewerRow.locator("[data-slot='select-trigger']"),
      page.getByRole("option", { name: "所有者" }),
    );
    await expect(page.getByRole("option", { name: "所有者" })).toBeVisible();
    await page.keyboard.press("Escape");
  });
});

test.describe("403, 401 and error states", () => {
  test("suspended org pages show the no-permission card with the server message", async ({
    page,
    browser,
  }, testInfo) => {
    const seed = loadSeed();
    // Slot 4 is reserved for this spec; each (viewport, retry) gets an
    // isolated org. (console-pages uses slot 0, console-actions 1-3.)
    const org = oneTimeSlot(seed.console_orgs, testInfo, 4);

    // Log in while the org is still active: a suspended org rejects fresh
    // logins (only existing sessions stay valid for GET /session + logout).
    await login(page, org.owner);

    // Suspend the console org through the real ops-api as the ops admin.
    const opsContext = await browser.newContext();
    const opsPage = await opsContext.newPage();
    await loginAsOpsAdmin(opsPage);
    const OpsStatus = await opsPage.evaluate(
      async (orgId) => {
        const sessionRes = await fetch("/ops/api/session", { credentials: "same-origin" });
        const session = (await sessionRes.json()) as { csrf_token: string };
        const res = await fetch(`/ops/api/orgs/${encodeURIComponent(orgId)}/suspend`, {
          method: "POST",
          credentials: "same-origin",
          headers: { "x-csrf-token": session.csrf_token, Origin: window.location.origin },
        });
        return res.status;
      },
      org.id,
    );
    expect(OpsStatus).toBe(200);

    try {
      // The owner session stays valid (GET /session is allowed) but page
      // fetches get 403 organization_suspended → the no-permission card.
      await page.goto("/projects");
      const card = page.getByTestId("forbidden-card");
      await expect(card).toBeVisible();
      await expect(card).toContainText("没有权限");
      await expect(card).toContainText("当前组织已被挂起，请联系管理员");
    } finally {
      await opsPage.evaluate(
        async (orgId) => {
          const sessionRes = await fetch("/ops/api/session", { credentials: "same-origin" });
          const session = (await sessionRes.json()) as { csrf_token: string };
          await fetch(`/ops/api/orgs/${encodeURIComponent(orgId)}/resume`, {
            method: "POST",
            credentials: "same-origin",
            headers: { "x-csrf-token": session.csrf_token, Origin: window.location.origin },
          });
        },
        org.id,
      );
      await opsContext.close();
    }
  });

  test("a 401 from a client write redirects to /login", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 5);
    await login(page, org.owner);
    await page.goto(`/keys?project=${org.project.id}`);
    const row = page.getByRole("grid", { name: "API Key 列表" }).getByRole("row").filter({ hasText: org.api_key.name });
    await expect(row).toBeVisible();

    // Expire the session, then trigger a client write.
    await page.context().clearCookies();
    await row.getByRole("button", { name: "禁用" }).click();
    await expect(page).toHaveURL(/\/login$/);
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
  });

  test("a CSRF rejection shows the inline error card with a copyable request_id", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 5);
    await login(page, org.owner);
    await page.goto(`/keys?project=${org.project.id}`);

    // Tamper with X-CSRF-Token: the API rejects with 403 csrf_failed.
    await page.route("**/console/api/keys/*/disable", async (route) => {
      const headers = { ...route.request().headers(), "x-csrf-token": "tampered-token" };
      await route.continue({ headers });
    });
    const row = page.getByRole("grid", { name: "API Key 列表" }).getByRole("row").filter({ hasText: org.api_key.name });
    const disableButton = row.getByRole("button", { name: "禁用" });
    // The row's disable click fails inline; the row action button "禁用" stays
    // visible (not revoked) and an alert card appears in the row.
    await disableButton.click();
    const alert = row.locator("[data-slot='alert-root']");
    await expect(alert).toBeVisible();
    await expect(alert).toContainText("请求校验失败，请刷新页面后重试");
    await expect(alert.locator("[data-testid='request-id']")).toHaveText(/^req_/);
    await expect(alert.getByRole("button", { name: "复制 request_id" })).toBeVisible();
    // The key was not disabled.
    await expect(row).toContainText("启用中");
  });
});
