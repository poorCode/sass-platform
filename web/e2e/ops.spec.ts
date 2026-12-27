import { test, expect } from "@playwright/test";
import type { Page } from "@playwright/test";
import {
  loadSeed,
  loginAsOpsAdmin,
  oneTimeSlot,
  selectCapsuleOption,
  waitForToastsGone,
} from "./helpers";

/** The form's inline Alert (excludes Next.js's route announcer role="alert"). */
function opsAlert(page: Page) {
  return page.locator("[data-slot='alert-root']");
}

/** The confirmation AlertDialog (toasts also use role alertdialog). */
function confirmDialog(page: Page) {
  return page.locator("[data-slot='alert-dialog-dialog']");
}

/** Active (non-exiting) toast title. */
async function expectToast(page: Page, text: string) {
  await expect(
    page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: text }).first(),
  ).toBeVisible();
}

/** Unique per (run suffix, viewport project, retry). */
function runTag(testInfo: { project: { name: string }; retry: number }): string {
  return `${loadSeed().suffix}-${testInfo.project.name}-${testInfo.retry}`;
}

/**
 * T-OPS-10: minimal internal ops console `(ops)` route group
 * (docs/architecture/ops-console.md §5) — login, model list/create/edit/status
 * change/add price, org provisioning (one-time invite link), org suspend/resume,
 * quota edit, user search/disable/reset link (one-time), 401 → /ops/login,
 * CSRF failure prompt, Chinese only, light / dark theme. Runs in both Playwright
 * viewports (desktop 1440×900, mobile 390×844).
 */
test.describe("ops login", () => {
  test("shows the ops login card and unified credential error copy", async ({ page }) => {
    await page.goto("/ops/login");
    await expect(page).toHaveTitle("运维登录 · 模型开放平台");
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
    await expect(page.getByText("模型开放平台 · 运维后台")).toBeVisible();
    const seed = loadSeed();
    for (const credentials of [
      { email: seed.ops_admin.email, password: "definitely-wrong-password-1" },
      { email: `nobody-${seed.suffix}@example.com`, password: "definitely-wrong-password-1" },
    ]) {
      await page.goto("/ops/login");
      await page.getByLabel("邮箱", { exact: true }).fill(credentials.email);
      await page.getByLabel("密码", { exact: true }).fill(credentials.password);
      await page.getByRole("button", { name: "登录", exact: true }).click();
      const alert = opsAlert(page);
      await expect(alert).toBeVisible();
      await expect(alert).toContainText("邮箱或密码错误");
      await expect(page).toHaveURL(/\/ops\/login/);
    }
  });

  test("already logged-in ops users are redirected from /ops/login to /ops/models", async ({
    page,
  }) => {
    await loginAsOpsAdmin(page);
    await expect(page).toHaveURL(/\/ops\/models$/);
    await page.goto("/ops/login");
    await expect(page).toHaveURL(/\/ops\/models$/);
  });

  test("redirects /ops and protected ops pages to /ops/login when unauthenticated", async ({
    page,
  }) => {
    await page.goto("/ops");
    await expect(page).toHaveURL(/\/ops\/login$/);
    await page.goto("/ops/models");
    await expect(page).toHaveURL(/\/ops\/login$/);
    await page.goto("/ops/orgs");
    await expect(page).toHaveURL(/\/ops\/login$/);
    await page.goto("/ops/users");
    await expect(page).toHaveURL(/\/ops\/login$/);
  });

  test("429 too_many_attempts shows a Retry-After countdown and disables submit", async ({
    page,
  }) => {
    const seed = loadSeed();
    const lockEmail = `ops-lock-${seed.suffix}@example.com`;
    await page.goto("/ops/login");
    for (let i = 0; i < 12; i++) {
      const submit = page.getByRole("button", { name: /登录|请等待/ });
      if ((await submit.count()) === 0 || !(await submit.isEnabled())) break;
      await page.getByLabel("邮箱", { exact: true }).fill(lockEmail);
      await page.getByLabel("密码", { exact: true }).fill("wrong-password-attempt");
      await submit.click();
      await expect(opsAlert(page)).toBeVisible();
    }
    const alert = opsAlert(page);
    await expect(alert).toContainText("尝试次数过多");
    await expect(alert).toContainText(/秒后可重试/);
    await expect(page.getByRole("button", { name: /请等待 \d+ 秒/ })).toBeDisabled();
  });
});

test.describe.serial("ops models", () => {
  test("lists models with status filter, search and empty state", async ({ page }) => {
    await loginAsOpsAdmin(page);
    await expect(page).toHaveTitle("模型目录 · 模型开放平台");
    await expect(page.getByRole("heading", { name: "模型目录", level: 1 })).toBeVisible();
    const table = page.getByRole("grid", { name: "模型列表" });
    await expect(table.getByRole("link", { name: "gpt-x" })).toBeVisible();
    await expect(table.getByRole("link", { name: "claude-x" })).toBeVisible();
    await expect(table.getByText("输入 $1.00 / 输出 $2.00 / 1M tokens")).toBeVisible();

    // Search capsule commits on its own 300ms after typing stops (no button).
    await page.getByLabel("搜索 model_name").fill("claude");
    await expect(page).toHaveURL(/\/ops\/models\?q=claude$/);
    await expect(table.getByRole("link", { name: "claude-x" })).toBeVisible();
    await expect(table.getByRole("link", { name: "gpt-x" })).toHaveCount(0);
    // Enter commits immediately.
    await page.getByLabel("搜索 model_name").press("Enter");
    await expect(table.getByRole("link", { name: "claude-x" })).toBeVisible();
    await expect(table.getByRole("link", { name: "gpt-x" })).toHaveCount(0);

    // Status filter capsule writes ?status= and narrows the list.
    await page.getByLabel("搜索 model_name").fill("");
    await page.getByLabel("搜索 model_name").press("Enter");
    await expect(page).toHaveURL(/\/ops\/models$/);
    await selectCapsuleOption(
      page.locator("[aria-label='状态筛选']"),
      page.getByRole("menuitemradio", { name: "已弃用" }),
    );
    await expect(page).toHaveURL(/status=deprecated/);
    await selectCapsuleOption(
      page.locator("[aria-label='状态筛选']"),
      page.getByRole("menuitemradio", { name: "全部状态" }),
    );
    await expect(page).toHaveURL(/\/ops\/models$/);

    // Status filter via the URL: no retired models -> empty state.
    await page.goto("/ops/models?status=retired&q=no-such-model");
    await expect(page.getByText("没有找到模型")).toBeVisible();
    await page.getByRole("button", { name: "清除筛选" }).click();
    await expect(page).toHaveURL(/\/ops\/models$/);
  });

  test("creates a model, edits it, walks the status machine and adds a price version", async ({
    page,
  }, testInfo) => {
    // Long mobile flow: several dialogs whose footer buttons sit behind the
    // bottom-end toast region (waited out between steps).
    test.slow();
    const tag = runTag(testInfo);
    const modelName = `ops-e2e-${tag}`;
    await loginAsOpsAdmin(page);
    await page.getByRole("button", { name: "新建模型" }).first().click();
    await expect(page).toHaveURL(/\/ops\/models\/new$/);
    await expect(page.getByRole("heading", { name: "新建模型", level: 1 })).toBeVisible();

    // Client-side validation errors (no request sent).
    await page.getByRole("button", { name: "创建模型" }).click();
    await expect(opsAlert(page)).toContainText("请修正表单中标红的字段");

    await page.getByLabel(/模型名称/).fill(modelName);
    await page.getByLabel(/提供方/).fill("openai");
    await page.getByLabel(/路由模型 ID/).fill(`openai/${modelName}`);
    await page.getByLabel(/上下文窗口/).fill("128000");
    await page.getByLabel(/输出上限/).fill("4096");
    await page.getByRole("button", { name: "创建模型" }).click();

    // Success -> detail page.
    await expect(page).toHaveURL(/\/ops\/models\/mdl_[^/]+$/);
    await expect(page.getByRole("heading", { name: modelName, level: 1 })).toBeVisible();
    await expect(page.getByText("可用", { exact: true }).first()).toBeVisible();

    // model_name is read-only on the detail form.
    const infoCard = page.getByRole("group", { name: "基本信息" });
    await expect(infoCard.getByRole("button", { name: "保存基本信息" })).toBeVisible();
    const nameField = infoCard.getByLabel(/模型名称/);
    await expect(nameField).toBeDisabled();
    await expect(nameField).toHaveValue(modelName);

    // pt 倍率 defaults to 1.000000 on create and is shown on the detail page/form.
    const multiplierField = infoCard.getByLabel(/pt 倍率/);
    await expect(multiplierField).toHaveValue("1.000000");
    await expect(page.getByTestId("model-pt-multiplier")).toContainText("1.000000（原价）");

    // Edit basic info: provider -> toast + refreshed value.
    const providerField = infoCard.getByLabel(/提供方/);
    await expect(providerField).toHaveValue("openai");
    await providerField.fill("openai-e2e");
    await infoCard.getByRole("button", { name: "保存基本信息" }).click();
    await expectToast(page, "模型已保存");
    await expect(infoCard.getByLabel(/提供方/)).toHaveValue("openai-e2e");

    // Edit the pt 倍率: 1.500000 (折后价) then 0 (不扣预算) — optimistic lock
    // version advances after each save and the summary/field refresh.
    await infoCard.getByLabel(/pt 倍率/).fill("1.5");
    await infoCard.getByRole("button", { name: "保存基本信息" }).click();
    await expectToast(page, "模型已保存");
    await expect(page.getByTestId("model-pt-multiplier")).toContainText("1.500000（折后价）");
    await expect(infoCard.getByLabel(/pt 倍率/)).toHaveValue("1.500000");
    await infoCard.getByLabel(/pt 倍率/).fill("0");
    await infoCard.getByRole("button", { name: "保存基本信息" }).click();
    await expectToast(page, "模型已保存");
    await expect(page.getByTestId("model-pt-multiplier")).toContainText("不扣预算");

    // Invalid multiplier is rejected client-side (no request).
    await infoCard.getByLabel(/pt 倍率/).fill("1.1234567");
    await infoCard.getByRole("button", { name: "保存基本信息" }).click();
    await expect(opsAlert(page)).toContainText("请修正表单中标红的字段");
    await expect(infoCard.getByText("pt 倍率需为 0 到 1000 之间、最多 6 位小数的非负数")).toBeVisible();

    // Status machine: active -> disabled -> active (no confirmation).
    await page.getByRole("button", { name: "停用", exact: true }).click();
    await expectToast(page, "状态已更新为「已停用」");
    await expect(page.getByRole("button", { name: "启用", exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "停用", exact: true })).toHaveCount(0);
    await page.getByRole("button", { name: "启用", exact: true }).click();
    await expectToast(page, "状态已更新为「可用」");
    // On mobile the bottom-end toast overlaps the confirmation dialog footer;
    // let it dismiss (it pauses while hovered) before opening the next dialog.
    await waitForToastsGone(page);

    // active -> deprecated requires confirmation; dialog explains the 30-day rule.
    await page.getByRole("button", { name: "标记弃用" }).click();
    const deprecateDialog = confirmDialog(page);
    await expect(deprecateDialog).toContainText("确认标记为已弃用？");
    await expect(deprecateDialog).toContainText("30 天");
    await deprecateDialog.getByRole("button", { name: "标记弃用" }).click();
    await expectToast(page, "状态已更新为「已弃用」");
    await expect(page.getByRole("button", { name: "恢复为可用" })).toBeVisible();

    // Let the success toast dismiss first: on mobile its bottom-end region
    // overlaps the confirmation dialog's footer buttons and intercepts clicks.
    await waitForToastsGone(page);

    // deprecated -> retired is rejected before the 30-day notice (retire_too_early)
    // and surfaces the server message with a copyable request_id.
    await page.getByRole("button", { name: "退役", exact: true }).click();
    const retireDialog = confirmDialog(page);
    await expect(retireDialog).toContainText("deprecated_at");
    await expect(retireDialog).toContainText("30 天");
    await retireDialog.getByRole("button", { name: "退役", exact: true }).click();
    const errorAlert = opsAlert(page).filter({ hasText: "notice period" });
    await expect(errorAlert).toBeVisible();
    await expect(errorAlert.locator("[data-testid='request-id']")).toHaveText(/^req_/);
    await expect(errorAlert.getByRole("button", { name: "复制 request_id" })).toBeVisible();

    // Add a price version (append-only, half-open interval explained).
    await page.getByRole("button", { name: "新增价格版本" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("半开区间");
    await expect(dialog).toContainText("只增不改");
    const month = testInfo.project.name === "mobile" ? 2 : 1;
    const uniqueFrom = `2027-0${month}-0${testInfo.retry + 1}T00:00:00Z`;
    await dialog.getByLabel(/生效时间/).fill(uniqueFrom);
    await dialog.getByLabel(/输入单价/).fill("1000000");
    await dialog.getByLabel(/输出单价/).fill("2000000");
    await dialog.getByLabel(/缓存读取单价/).fill("250000");
    await dialog.getByRole("button", { name: "新增价格" }).click();
    await expectToast(page, "价格版本已新增");
    await expect(page.getByRole("grid", { name: "价格版本列表" })).toContainText("$0.25");
  });
});

test.describe.serial("ops orgs", () => {
  test("creates an Organization and shows the invite link + token only once", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const tag = runTag(testInfo);
    const orgName = `Ops E2E Org ${tag}`;
    await loginAsOpsAdmin(page);
    await page.getByRole("link", { name: "Organization", exact: true }).click();
    await expect(page).toHaveURL(/\/ops\/orgs$/);
    await expect(page.getByRole("heading", { name: "Organization", level: 1 })).toBeVisible();
    await expect(page.getByRole("grid", { name: "Organization 列表" })).toBeVisible();
    // Search by name via the URL query (the seeded ops orgs fill the first page).
    await page.goto(`/ops/orgs?q=${encodeURIComponent(seed.org_name)}`);
    await expect(page.getByRole("grid", { name: "Organization 列表" })).toContainText(seed.org_name);
    await page.goto("/ops/orgs");

    await page.getByRole("button", { name: "开通 Organization" }).click();
    const dialog = page.getByRole("dialog", { name: "开通 Organization" });
    await dialog.getByLabel("Organization 名称").fill(orgName);
    await dialog.getByLabel("首任 Owner 邮箱").fill(`owner-${tag}@example.com`);
    await dialog.getByRole("button", { name: "开通", exact: true }).click();

    // One-time secret display: invite link + token with copy buttons.
    const secret = page.locator("[data-slot='one-time-secret']");
    await expect(secret).toBeVisible();
    const link = secret.getByTestId("one-time-link");
    const token = secret.getByTestId("one-time-token");
    await expect(link).toHaveText(new RegExp(`^${seed.site_origin}/invite/[A-Za-z0-9_-]{20,}$`));
    await expect(token).toHaveText(/^[A-Za-z0-9_-]{20,}$/);
    await expect(secret.getByRole("button", { name: "复制邀请链接" })).toBeVisible();
    await expect(secret.getByRole("button", { name: "复制一次性令牌" })).toBeVisible();
    await expect(secret).toContainText("仅显示这一次");

    // Closing the dialog discards the token; the org now appears in the list.
    await page.getByRole("button", { name: "完成" }).click();
    await expect(page.locator("[data-slot='one-time-secret']")).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "Organization 列表" })).toContainText(orgName);

    // Re-opening the create dialog shows a fresh form, never the previous token.
    await page.getByRole("button", { name: "开通 Organization" }).click();
    const reopened = page.getByRole("dialog", { name: "开通 Organization" });
    await expect(reopened.getByLabel("Organization 名称")).toHaveValue("");
    await expect(page.locator("[data-slot='one-time-secret']")).toHaveCount(0);
  });

  test("suspends and resumes an Organization with confirmation", async ({ page }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.ops_orgs, testInfo, 0);
    await loginAsOpsAdmin(page);
    await page.goto(`/ops/orgs/${org.id}`);
    await expect(page.getByRole("heading", { name: org.name, level: 1 })).toBeVisible();
    await expect(page.getByRole("grid", { name: "Project 列表" })).toBeVisible();

    await page.getByRole("button", { name: "挂起 Organization" }).click();
    const dialog = confirmDialog(page);
    await expect(dialog).toContainText("确认挂起该 Organization？");
    await expect(dialog).toContainText("无法登录控制台");
    await expect(dialog).toContainText("API 调用都会被拒绝");
    await dialog.getByRole("button", { name: "确认挂起" }).click();
    await expectToast(page, "Organization 已挂起");
    await expect(page.getByText("已挂起", { exact: true }).first()).toBeVisible();
    await expect(page.getByRole("button", { name: "恢复 Organization" })).toBeVisible();

    await page.getByRole("button", { name: "恢复 Organization" }).click();
    await expectToast(page, "Organization 已恢复");
    await expect(page.getByText("正常", { exact: true }).first()).toBeVisible();
    await expect(page.getByRole("button", { name: "挂起 Organization" })).toBeVisible();
  });

  test("edits the four quota dimensions with optimistic project_version", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.ops_orgs, testInfo, 1);
    const project = oneTimeSlot(seed.ops_projects, testInfo, 1);
    await loginAsOpsAdmin(page);
    await page.goto(`/ops/orgs/${org.id}?project=${project.id}`);
    await expect(page.getByRole("grid", { name: "Project 列表" })).toContainText(project.name);
    await expect(page.getByRole("grid", { name: "Project 列表" })).toContainText("RPM 600");
    await expect(page.getByText("配额编辑 ·")).toBeVisible();

    await page.getByLabel("RPM（每分钟请求数）").fill("720");
    await page.getByLabel("TPM（每分钟 token 数）").fill("300000");
    await page.getByLabel("并发数").fill("80");
    await page.getByLabel("月度 token 额度（0 表示不限）").fill("20000000");
    await page.getByRole("button", { name: "保存配额" }).click();
    await expectToast(page, "配额已更新");
    await expect(page.getByRole("grid", { name: "Project 列表" })).toContainText(
      "RPM 720 · TPM 300000 · 并发 80 · 月额度 20000000",
    );
    await expect(page.getByLabel("RPM（每分钟请求数）")).toHaveValue("720");
  });
});

test.describe.serial("ops users", () => {
  test("searches a user, disables/enables and shows the reset link once", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const target = oneTimeSlot(seed.ops_users, testInfo, 0);
    await loginAsOpsAdmin(page);
    await page.getByRole("link", { name: "用户", exact: true }).click();
    await expect(page).toHaveURL(/\/ops\/users$/);
    await expect(page.getByRole("heading", { name: "用户", level: 1 })).toBeVisible();

    // Exact email search is required (client-side validation on Enter).
    await page.getByRole("searchbox", { name: "邮箱（精确匹配）" }).press("Enter");
    await expect(page.locator("[data-slot='field-error']")).toContainText("请输入要搜索的邮箱");

    // Unknown email -> not-found empty state.
    await page.getByLabel("邮箱（精确匹配）").fill(`missing-${seed.suffix}@example.com`);
    await page.getByRole("searchbox", { name: "邮箱（精确匹配）" }).press("Enter");
    await expect(page).toHaveURL(/\/ops\/users\?email=/);
    await expect(page.getByText("未找到该邮箱对应的用户")).toBeVisible();

    // Known email -> user info card (status, last_login_at, orgs).
    await page.getByLabel("邮箱（精确匹配）").fill(target.email);
    await page.getByRole("searchbox", { name: "邮箱（精确匹配）" }).press("Enter");
    const card = page.getByRole("group", { name: "用户信息" });
    await expect(card).toContainText(target.email);
    await expect(card).toContainText("正常");
    await expect(card).toContainText("从未登录");
    await expect(card).toContainText(seed.org_name);

    // Disable (AlertDialog confirm) -> status becomes 已停用.
    await page.getByRole("button", { name: "停用", exact: true }).click();
    const disableDialog = confirmDialog(page);
    await expect(disableDialog).toContainText("确认停用该用户？");
    await disableDialog.getByRole("button", { name: "确认停用" }).click();
    await expectToast(page, "用户已停用");
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText("已停用");

    // Enable -> status returns to 正常.
    await page.getByRole("button", { name: "启用", exact: true }).click();
    await expectToast(page, "用户已启用");
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText("正常");

    // Generate reset link (AlertDialog confirm) -> one-time link + token.
    await page.getByRole("button", { name: "生成密码重置链接" }).click();
    const resetDialog = confirmDialog(page);
    await expect(resetDialog).toContainText("确认生成密码重置链接？");
    await resetDialog.getByRole("button", { name: "生成重置链接" }).click();
    const secret = page.locator("[data-slot='one-time-secret']");
    await expect(secret).toBeVisible();
    await expect(secret.getByTestId("one-time-link")).toHaveText(
      new RegExp(`^${seed.site_origin}/reset/[A-Za-z0-9_-]{20,}$`),
    );
    await expect(secret.getByTestId("one-time-token")).toHaveText(/^[A-Za-z0-9_-]{20,}$/);
    await expect(secret).toContainText("仅显示这一次");

    // Reloading the page loses the one-time secret (not persisted).
    await page.reload();
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText(target.email);
    await expect(page.locator("[data-slot='one-time-secret']")).toHaveCount(0);
  });
});

test.describe("ops session and CSRF handling", () => {
  test("a 401 on page load redirects to /ops/login", async ({ page }) => {
    await loginAsOpsAdmin(page);
    await page.goto("/ops/models");
    await expect(page.getByRole("heading", { name: "模型目录", level: 1 })).toBeVisible();
    await page.context().clearCookies();
    await page.goto("/ops/orgs");
    await expect(page).toHaveURL(/\/ops\/login$/);
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();
  });

  test("a 401 from a client write action redirects to /ops/login", async ({ page }, testInfo) => {
    const target = oneTimeSlot(loadSeed().ops_users, testInfo, 1);
    await loginAsOpsAdmin(page);
    await page.goto(`/ops/users?email=${encodeURIComponent(target.email)}`);
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText(target.email);
    await page.context().clearCookies();
    await page.getByRole("button", { name: "停用", exact: true }).click();
    await confirmDialog(page).getByRole("button", { name: "确认停用" }).click();
    await expect(page).toHaveURL(/\/ops\/login$/);
  });

  test("a CSRF failure shows a clear prompt with a copyable request_id", async ({
    page,
  }, testInfo) => {
    const target = oneTimeSlot(loadSeed().ops_users, testInfo, 2);
    await loginAsOpsAdmin(page);
    await page.goto(`/ops/users?email=${encodeURIComponent(target.email)}`);
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText(target.email);

    // Tamper with X-CSRF-Token on the way out: ops-api rejects with 403 csrf_failed.
    await page.route("**/ops/api/users/*/disable", async (route) => {
      const headers = { ...route.request().headers(), "x-csrf-token": "tampered-token" };
      await route.continue({ headers });
    });
    await page.getByRole("button", { name: "停用", exact: true }).click();
    const dialog = confirmDialog(page);
    await dialog.getByRole("button", { name: "确认停用" }).click();
    const alert = opsAlert(page);
    await expect(alert).toContainText("请求校验失败，请刷新页面后重试");
    await expect(alert.locator("[data-testid='request-id']")).toHaveText(/^req_/);
    await expect(alert.getByRole("button", { name: "复制 request_id" })).toBeVisible();
    // The status did not change (request rejected).
    await expect(page.getByRole("group", { name: "用户信息" })).toContainText("正常");
  });
});

test.describe("ops presentation constraints", () => {
  test("ops pages are Chinese only and have no horizontal overflow", async ({ page }) => {
    await page.goto("/ops/login");
    const loginLang = await page.locator("html").getAttribute("lang");
    expect(loginLang).toBe("zh-CN");
    await expect(page.getByRole("button", { name: "登录", exact: true })).toBeVisible();

    await loginAsOpsAdmin(page);
    for (const path of ["/ops/models", "/ops/orgs", "/ops/users"]) {
      await page.goto(path);
      const lang = await page.locator("html").getAttribute("lang");
      expect(lang, path).toBe("zh-CN");
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - window.innerWidth,
      );
      expect(overflow, `${path} horizontal overflow`).toBeLessThanOrEqual(0);
      // Minimal layout: no tenant sidebar, no AppShell nav landmarks.
      await expect(page.getByRole("complementary", { name: "侧边栏" })).toHaveCount(0);
      await expect(page.getByRole("navigation", { name: "主导航" })).toHaveCount(0);
    }
  });

  test("ops pages follow the OS dark preference and offer the theme toggle", async ({
    browser,
  }) => {
    const context = await browser.newContext({ colorScheme: "dark" });
    const page = await context.newPage();
    await page.goto("/ops/login");
    await expect(page.locator("html")).toHaveClass(/dark/);
    const colors = await page.evaluate(() => {
      const style = getComputedStyle(document.body);
      return {
        dark: document.documentElement.classList.contains("dark"),
        theme: document.documentElement.dataset.theme,
        bg: style.backgroundColor,
        fg: style.color,
      };
    });
    expect(colors).toEqual({
      dark: true,
      theme: "dark",
      bg: "rgb(15, 15, 17)",
      fg: "rgb(250, 250, 250)",
    });

    await loginAsOpsAdmin(page);
    const toggle = page.getByRole("banner").getByRole("button", { name: "切换主题" });
    await expect(toggle).toBeVisible();
    await toggle.click();
    await expect(page.locator("html")).toHaveClass(/light/);
    await context.close();
  });
});

test("ops logout returns to /ops/login and revokes the session", async ({ page }) => {
  await loginAsOpsAdmin(page);
  await page.getByRole("button", { name: "退出登录" }).click();
  await expect(page).toHaveURL(/\/ops\/login$/);
  await gotoOpsAfterLogout(page);
});

async function gotoOpsAfterLogout(page: Page) {
  await page.goto("/ops/models");
  await expect(page).toHaveURL(/\/ops\/login$/);
}
