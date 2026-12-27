import { readFileSync } from "node:fs";
import { test, expect } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed, login, loginAsOwner, selectCapsuleOption } from "./helpers";

/**
 * T-WEB-04 (read-only pages): overview KPIs + usage curve + recent anomalies
 * (24h/7d/30d), /usage filters + KPIs + chart + model ranking + detail table
 * + async CSV export, /logs filters + cursor table + `?request_id=` deep-link
 * detail Sheet (desktop right sheet / mobile full-screen), /docs static
 * content, and the fresh-org empty states. Runs in both viewports.
 */
test.describe("overview", () => {
  test("shows 4 KPIs, the usage curve, range tabs and recent anomaly links", async ({ page }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, "/");
    await expect(page).toHaveTitle("概览 · 模型开放平台");

    const kpiGrid = page.getByTestId("overview-kpi-grid");
    await expect(kpiGrid).toBeVisible();
    for (const title of ["请求数", "Token 总量", "错误率", "平均延迟"]) {
      await expect(kpiGrid.getByRole("group", { name: title })).toBeVisible();
    }
    // KPI grid is 1 col (mobile) / 2 (sm) / 4 (lg) — the desktop viewport uses 4.
    if (isDesktop({ viewport: page.viewportSize() })) {
      const cols = await kpiGrid.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      expect(cols).toBe(4);
    } else {
      const cols = await kpiGrid.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      expect(cols).toBe(1);
    }

    // Usage curve card + anomalies card sit in a 1-col (mobile) / 2-col (lg) grid.
    const chartGrid = page.getByTestId("overview-chart-grid");
    await expect(chartGrid.getByRole("group", { name: "用量曲线" })).toBeVisible();
    await expect(chartGrid.getByRole("group", { name: "最近异常调用" })).toBeVisible();
    const chartCols = await chartGrid.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
    expect(chartCols).toBe(isDesktop({ viewport: page.viewportSize() }) ? 2 : 1);

    // The requests/tokens toggle re-renders the curve; the card links to /usage.
    await chartGrid.getByRole("button", { name: "Token" }).click();
    await expect(chartGrid.getByRole("button", { name: "Token" })).toHaveAttribute("aria-pressed", "true");
    await expect(chartGrid.getByRole("link", { name: "查看用量明细 →" })).toHaveAttribute("href", "/usage");

    // Recent anomalies list the seeded error calls and deep-link to /logs.
    const anomalies = page.getByTestId("overview-anomalies");
    await expect(anomalies).toBeVisible();
    const links = anomalies.getByRole("link");
    await expect(links.first()).toHaveAttribute("href", /\/logs\?request_id=req_e2e_/);
    await expect(anomalies).toContainText("rate_limit_exceeded");

    // Range tabs write ?range= into the URL.
    for (const [label, query] of [
      ["近 7 天", "range=7d"],
      ["近 30 天", "range=30d"],
    ] as const) {
      await page.getByRole("tab", { name: label }).click();
      await expect(page).toHaveURL(new RegExp(`\\?${query}$`));
      await expect(page.getByTestId("overview-kpi-grid").getByRole("group", { name: "请求数" })).toBeVisible();
    }
    await page.getByRole("tab", { name: "近 24 小时" }).click();
    await expect(page).toHaveURL(/\/$/);

    // Clicking an anomaly opens its detail drawer via ?request_id=.
    await anomalies.getByRole("link").first().click();
    await expect(page).toHaveURL(/\/logs\?request_id=req_e2e_/);
    await expect(page.getByRole("dialog", { name: "调用详情" })).toBeVisible();
    await expect(page.getByRole("dialog", { name: "调用详情" })).toContainText(seed.recent_error_request_ids[0]);
  });
});

test.describe("fresh-org empty states", () => {
  test("shows the guided empty states on overview, keys, usage, logs, projects and members", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const slotIndex = testInfo.project.name === "mobile" ? 1 : 0;
    const fresh = seed.console_orgs[slotIndex].fresh_owner;
    await login(page, fresh);

    await page.goto("/");
    await expect(page.getByText("还没有调用数据")).toBeVisible();
    await expect(page.getByRole("link", { name: "创建 API Key →" })).toHaveAttribute("href", "/keys");

    await page.goto("/keys");
    await expect(page.getByText("还没有可用的项目")).toBeVisible();
    await expect(page.getByRole("link", { name: "去创建项目" })).toHaveAttribute("href", "/projects");

    await page.goto("/usage");
    await expect(page.getByRole("tablist", { name: "时间范围" })).toBeVisible();
    await expect(page.getByText("暂无模型排行")).toBeVisible();

    await page.goto("/logs");
    await expect(page.getByText("最近 24 小时没有调用记录")).toBeVisible();

    await page.goto("/projects");
    await expect(page.getByText("还没有项目")).toBeVisible();
    await expect(page.getByRole("button", { name: "新建项目" }).first()).toBeVisible();

    await page.goto("/members");
    await expect(page.getByRole("grid", { name: "成员列表" })).toContainText(fresh.email);
    await expect(page.getByText("还没有邀请记录")).toBeVisible();
  });
});

test.describe("usage page", () => {
  test("shows KPIs, trend chart, model ranking, detail table and filters written to the URL", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/usage");
    await expect(page).toHaveTitle("用量查询 · 模型开放平台");

    const kpiGrid = page.getByTestId("usage-kpi-grid");
    await expect(kpiGrid).toBeVisible();
    for (const title of ["请求数", "Token（输入 / 输出 / 缓存）", "Token 总量", "错误率"]) {
      await expect(kpiGrid.getByRole("group", { name: title })).toBeVisible();
    }

    const chartGrid = page.getByTestId("usage-chart-grid");
    await expect(chartGrid.getByRole("group", { name: "用量趋势" })).toBeVisible();
    await expect(chartGrid.getByRole("group", { name: "按模型排行（Token 总量）" })).toBeVisible();
    const chartCols = await chartGrid.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
    expect(chartCols).toBe(isDesktop({ viewport: page.viewportSize() }) ? 2 : 1);

    // Detail table: model dimension rows show the public model names.
    const table = page.getByRole("grid", { name: "用量明细" });
    await expect(table).toBeVisible();
    await expect(table).toContainText("gpt-x");
    await expect(table).toContainText("claude-x");

    // Range preset writes ?range=30d (server re-fetches).
    await page.getByRole("tab", { name: "近 30 天" }).click();
    await expect(page).toHaveURL(/range=30d/);
    await expect(page.getByTestId("usage-kpi-grid").getByRole("group", { name: "请求数" })).toBeVisible();

    // Granularity hour writes ?granularity=hour and shows hour buckets.
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await expect(page).not.toHaveURL(/range=30d/);
    await selectCapsuleOption(
      page.locator("[aria-label='粒度']"),
      page.getByRole("menuitemradio", { name: "小时" }),
    );
    await expect(page).toHaveURL(/granularity=hour/);

    // Custom range applies from/to.
    await page.getByRole("tab", { name: "自定义" }).click();
    await expect(page).toHaveURL(/range=custom/);
    await expect(page.getByLabel("开始时间")).toBeVisible();
    await expect(page.getByLabel("结束时间")).toBeVisible();

    // Key filter writes ?key=.
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await selectCapsuleOption(
      page.locator("[aria-label='Key 筛选']"),
      page.getByRole("menuitemradio", { name: "E2E 主 Key" }),
    );
    await expect(page).toHaveURL(/key=/);
  });

  test("exports CSV and downloads it directly when the job completes", async ({ page }) => {
    await gotoAuthenticated(page, "/usage");
    const exportBox = page.getByTestId("usage-export");
    await expect(exportBox).toBeVisible();
    // The button submits the async job, polls until done and triggers the
    // download itself (no job id, no link: a file download starts directly).
    const downloadPromise = page.waitForEvent("download", { timeout: 20_000 });
    await exportBox.getByRole("button", { name: "导出 CSV" }).click();
    const download = await downloadPromise;
    expect(download.suggestedFilename()).toMatch(/^exp_[A-Z0-9]+\.csv$/);
    const filePath = await download.path();
    const csv = filePath ? readFileSync(filePath, "utf8") : "";
    expect(csv).toContain("request_id");
    await expect(exportBox.getByRole("button", { name: "导出中…" })).toHaveCount(0, { timeout: 20_000 });
  });
});

test.describe("logs page", () => {
  test("lists recent calls, filters, paginates and opens the request_id detail Sheet", async ({
    page,
  }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, "/logs");
    await expect(page).toHaveTitle("调用记录 · 模型开放平台");

    const table = page.getByRole("grid", { name: "调用记录" });
    await expect(table).toBeVisible();
    await expect(table).toContainText(seed.detail_request_id);
    await expect(table).toContainText(seed.estimated_request_id);
    await expect(table).toContainText(seed.error_detail_request_id);

    // Search capsule commits on its own 300ms after typing stops (no button).
    await page.getByRole("searchbox", { name: "error_code", exact: true }).fill("upstream_error");
    await expect(page).toHaveURL(/error_code=upstream_error/);
    await expect(page).not.toHaveURL(/request_id_filter/);
    await page.getByRole("button", { name: "清除筛选" }).first().click();
    await expect(page).not.toHaveURL(/error_code/);

    // Status filter capsule writes ?status=4xx and narrows to the 400 call.
    await selectCapsuleOption(
      page.locator("[aria-label='状态码类']"),
      page.getByRole("menuitemradio", { name: "4xx 客户端错误" }),
    );
    await expect(page).toHaveURL(/status=4xx/);
    await expect(table).toContainText(seed.error_detail_request_id);
    await expect(table).not.toContainText(seed.detail_request_id);

    // Clearing filters restores the default list.
    await page.getByRole("button", { name: "清除筛选" }).first().click();
    await expect(table).toContainText(seed.detail_request_id);

    // request_id search capsule writes ?request_id_filter= on Enter.
    await page.getByRole("searchbox", { name: "request_id", exact: true }).fill(seed.estimated_request_id);
    await page.getByRole("searchbox", { name: "request_id", exact: true }).press("Enter");
    await expect(page).toHaveURL(/request_id_filter=/);
    await expect(table).toContainText(seed.estimated_request_id);
    await expect(table).not.toContainText(seed.detail_request_id);

    // Row click opens the detail drawer via ?request_id= deep link.
    await table.getByRole("button", { name: seed.estimated_request_id }).click();
    await expect(page).toHaveURL(new RegExp(`request_id=${seed.estimated_request_id}`));
    const sheet = page.getByRole("dialog", { name: "调用详情" });
    await expect(sheet).toBeVisible();
    // Desktop right sheet (520px docked right) vs mobile full-screen (390x844).
    // Poll because the sheet slides in on open.
    if (isDesktop({ viewport: page.viewportSize() })) {
      await expect
        .poll(async () => {
          const box = await sheet.boundingBox();
          return box ? [Math.round(box.width), Math.round(box.x)] : null;
        })
        .toEqual([520, 1440 - 520]);
    } else {
      await expect
        .poll(async () => {
          const box = await sheet.boundingBox();
          return box ? [Math.round(box.x), Math.round(box.width), Math.round(box.height)] : null;
        })
        .toEqual([0, 390, 844]);
    }
    // Error explanation from the catalog + duration/TTFT/token snapshot/metered/usage_note/upstream summary/UsageEvent locator.
    await expect(sheet).toContainText("upstream_error");
    await expect(sheet).toContainText("上游（Router/推理）返回无效响应");
    await expect(sheet).toContainText("11.5s");
    await expect(sheet).toContainText("usage_missing_interrupted");
    await expect(sheet).toContainText("估算");
    await expect(sheet).toContainText("metered: true");
    await expect(sheet).toContainText("760");
    await expect(sheet).toContainText("upstream connection reset");
    await expect(sheet).toContainText("已找到对应 UsageEvent");
    await expect(sheet).toContainText("interrupted");
    await expect(sheet.getByRole("button", { name: "复制排查信息" })).toBeVisible();

    // Close drops ?request_id= and keeps the list.
    await sheet.getByRole("button", { name: "关闭详情" }).click();
    await expect(sheet).toBeHidden();
    await expect(page).not.toHaveURL(/request_id=/);
  });

  test("deep link for a metered 200 call shows the token snapshot and UsageEvent locator", async ({
    page,
  }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, `/logs?request_id=${encodeURIComponent(seed.detail_request_id)}`);
    const sheet = page.getByRole("dialog", { name: "调用详情" });
    await expect(sheet).toBeVisible();
    await expect(sheet).toContainText(seed.detail_request_id);
    await expect(sheet).toContainText("1,550");
    await expect(sheet).toContainText("240");
    await expect(sheet).toContainText("已计量");
    await expect(sheet).toContainText("已找到对应 UsageEvent");
    await expect(sheet).toContainText("success");
  });

  test("an unknown request_id shows the not-found empty state in the drawer", async ({ page }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, `/logs?request_id=${encodeURIComponent(seed.unknown_request_id)}`);
    const sheet = page.getByRole("dialog", { name: "调用详情" });
    await expect(sheet).toBeVisible();
    await expect(sheet).toContainText("未找到该调用记录");
    await expect(sheet).toContainText(seed.unknown_request_id);
  });
});

test.describe("console list pagination", () => {
  test("members and invitations paginate 20 per page with independent cursors", async ({ page }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, "/members");

    // The seeded main Org has 23+ active members → 20 on page 1, the rest
    // (including the developer, who sorts last) on the final page. Other
    // specs may accept seeded invitations in parallel, so page 2's exact
    // size is not pinned.
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable).toContainText(seed.owner.email);
    await expect(page.getByRole("heading", { name: "成员（20）" })).toBeVisible();
    const memberPager = page.getByRole("navigation", { name: "成员列表分页" });
    await expect(memberPager.getByRole("button", { name: "第 1 页" })).toHaveAttribute("aria-current", "page");
    await expect(memberPager.getByRole("button", { name: "上一页" })).toBeDisabled();
    await expect(memberPager.getByRole("button", { name: "第 2 页" })).toBeVisible();
    await memberPager.getByRole("button", { name: "第 2 页" }).click();
    await expect(page).toHaveURL(/mcursor=/);
    await expect(page.getByRole("heading", { name: /^成员（[1-9]\d*）$/ })).toBeVisible();
    await expect(page.getByRole("heading", { name: "成员（20）" })).toHaveCount(0);
    await expect(membersTable).toContainText(seed.developer.email);
    const memberPager2 = page.getByRole("navigation", { name: "成员列表分页" });
    await expect(memberPager2.getByRole("button", { name: "第 2 页" })).toHaveAttribute("aria-current", "page");
    await expect(memberPager2.getByRole("button", { name: "下一页" })).toBeDisabled();
    await memberPager2.getByRole("button", { name: "第 1 页" }).click();
    await expect(page).not.toHaveURL(/mcursor=/);
    await expect(page.getByRole("heading", { name: "成员（20）" })).toBeVisible();

    // Invitations (39 seeded) paginate with their own cursor (?icursor=) and
    // do not disturb the member list: page 1 = 20, page 2 = 19. The main
    // Org is shared with tests that accept invitations concurrently, so the
    // exact page-2 size is not pinned (it is smaller than page 1's 20).
    const invitePager = page.getByRole("navigation", { name: "邀请列表分页" });
    await expect(page.getByRole("heading", { name: "邀请（20）" })).toBeVisible();
    await invitePager.getByRole("button", { name: "第 2 页" }).click();
    await expect(page).toHaveURL(/icursor=/);
    await expect(page).not.toHaveURL(/mcursor=/);
    await expect(page.getByRole("heading", { name: "邀请（20）" })).toHaveCount(0);
    await expect(page.getByRole("heading", { name: /^邀请（[1-9]\d*）$/ })).toBeVisible();
    await expect(page.getByRole("heading", { name: "成员（20）" })).toBeVisible();
    await page.getByRole("navigation", { name: "邀请列表分页" }).getByRole("button", { name: "第 1 页" }).click();
    await expect(page).not.toHaveURL(/icursor=/);
    await expect(page.getByRole("heading", { name: "邀请（20）" })).toBeVisible();
  });
});

test.describe("docs page", () => {
  test("shows base info, code tabs with copy, SSE, model prices, error table and rate limits", async ({
    page,
  }) => {
    await loginAsOwner(page);
    await page.goto("/docs");
    await expect(page).toHaveTitle("接入文档与错误码 · 模型开放平台");

    // Base info block.
    await expect(page.getByRole("group", { name: "基础信息" })).toContainText("https://api.<domain>/v1");
    await expect(page.getByRole("group", { name: "基础信息" })).toContainText("Authorization: Bearer");
    await expect(page.getByRole("group", { name: "基础信息" })).toContainText("x-request-id");
    await expect(page.getByRole("group", { name: "基础信息" })).toContainText("X-Client-Request-Id");

    // Quick-start tabs: curl / Python / Node with copyable code blocks.
    const quick = page.getByRole("group", { name: "快速开始" });
    for (const tab of ["curl", "Python", "Node"]) {
      await quick.getByRole("tab", { name: tab }).click();
      await expect(quick.getByRole("tabpanel")).toBeVisible();
      await expect(quick.getByRole("button", { name: "复制代码" })).toBeVisible();
    }
    await quick.getByRole("tab", { name: "curl" }).click();
    await expect(quick.getByRole("tabpanel")).toContainText("chat/completions");

    // SSE example.
    await expect(page.getByRole("group", { name: "流式（SSE）示例" })).toContainText("data: [DONE]");

    // Model & price table from GET /models.
    const prices = page.getByRole("group", { name: "模型与价格" });
    await expect(prices.getByRole("table", { name: "模型与价格表" })).toContainText("gpt-x");
    await expect(prices.getByRole("table", { name: "模型与价格表" })).toContainText("claude-x");
    await expect(prices.getByRole("table", { name: "模型与价格表" })).toContainText("$1.00");

    // Error code table from the generated catalog.
    const errors = page.getByRole("group", { name: "错误码表" });
    const errorTable = errors.getByRole("table", { name: "错误码表" });
    await expect(errorTable).toContainText("rate_limit_exceeded");
    await expect(errorTable).toContainText("quota_exceeded");
    await expect(errorTable).toContainText("Retry-After");
    await expect(page.locator("#error-rate_limit_exceeded")).toBeVisible();

    // Rate limit explanation.
    const limits = page.getByRole("group", { name: "限流与重试" });
    await expect(limits).toContainText("x-should-retry");
    await expect(limits).toContainText("quota_exceeded");
    await expect(limits).toContainText("x-ratelimit-limit-requests");
  });
});
