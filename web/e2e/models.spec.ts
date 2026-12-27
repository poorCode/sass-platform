import { test, expect } from "@playwright/test";
import { gotoAuthenticated, isDesktop, selectCapsuleOption } from "./helpers";

/**
 * T-PQ-09 (/models part): 模型价格 page — KPI cards (可用模型 / 不扣预算模型 /
 * 最高输入价 / 最低输入价), search capsule (`?q=`), budget filter capsule
 * (`?budget=`), sort toggle (`?sort=`), model cards with USD list price and
 * discounted pt price columns, 不扣预算 marker, no 协议 badge, empty and error
 * states, Chinese-only / light-only presentation, nav active state and
 * document title. Runs in both Playwright viewports (desktop 1440×900, mobile
 * 390×844).
 */
test.describe("models page (/models 模型价格)", () => {
  test("shows KPI cards, title, active nav and the three model cards", async ({ page }) => {
    await gotoAuthenticated(page, "/models");

    await expect(page).toHaveTitle("模型价格 · 模型开放平台");
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("模型价格");
    await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveCount(0);

    // Sidebar active state (mobile: open the navigation sheet first).
    if (!isDesktop({ viewport: page.viewportSize() })) {
      await page.getByRole("button", { name: "打开导航" }).click();
    }
    const nav = page.getByRole("navigation", { name: "主导航" });
    await expect(nav.getByRole("link", { name: "模型价格", exact: true })).toHaveAttribute(
      "aria-current",
      "page",
    );
    if (!isDesktop({ viewport: page.viewportSize() })) {
      await page.keyboard.press("Escape");
      await expect(page.getByRole("dialog", { name: "导航" })).toBeHidden();
    }

    // Four KPI cards from GET /models/summary. The model catalog is global and
    // ops.spec.ts creates models concurrently, so counts are asserted as lower
    // bounds over the three seeded fixtures (gpt-x, claude-x, embed-x; embed-x
    // is non-budget; max input claude-x $3.00, min embed-x $0.10 — ops-created
    // models have no price version and cannot move the extremes).
    const kpiGrid = page.getByTestId("models-kpi-grid");
    await expect(kpiGrid).toBeVisible();
    const cols = await kpiGrid.evaluate(
      (el) => getComputedStyle(el).gridTemplateColumns.split(" ").length,
    );
    expect(cols).toBe(isDesktop({ viewport: page.viewportSize() }) ? 4 : 1);
    const available = kpiGrid.getByRole("group", { name: "可用模型" });
    const availableCount = Number(/(\d+)\s*个/.exec(await available.innerText())?.[1] ?? "0");
    expect(availableCount).toBeGreaterThanOrEqual(3);
    const nonBudget = kpiGrid.getByRole("group", { name: "不扣预算模型" });
    const nonBudgetCount = Number(/(\d+)\s*个/.exec(await nonBudget.innerText())?.[1] ?? "0");
    expect(nonBudgetCount).toBeGreaterThanOrEqual(1);
    await expect(nonBudget).toContainText("费用由公司承担，不计入你的预算");
    const maxPrice = kpiGrid.getByRole("group", { name: "最高输入价" });
    await expect(maxPrice).toContainText("$3.00 /M");
    await expect(maxPrice).toContainText("claude-x");
    const minPrice = kpiGrid.getByRole("group", { name: "最低输入价" });
    await expect(minPrice).toContainText("$0.10 /M");
    await expect(minPrice).toContainText("embed-x");

    // Section heading + explanation.
    await expect(page.getByRole("heading", { name: "全部模型", level: 2 })).toBeVisible();
    await expect(page.getByText("原价 = 列表价（USD / 1M tokens）")).toBeVisible();

    // Model cards: gpt-x 原价 (1.0), claude-x 折后价 (1.5), embed-x 不扣预算 (0).
    const grid = page.getByTestId("models-grid");
    const gridCols = await grid.evaluate(
      (el) => getComputedStyle(el).gridTemplateColumns.split(" ").length,
    );
    expect(gridCols).toBe(isDesktop({ viewport: page.viewportSize() }) ? 3 : 1);
    // The three seeded fixtures render as cards (other specs may add models to
    // the shared catalog concurrently).
    for (const name of ["gpt-x", "claude-x", "embed-x"]) {
      await expect(grid.getByRole("group", { name, exact: true })).toBeVisible();
    }

    const gpt = grid.getByRole("group", { name: "gpt-x", exact: true });
    await expect(gpt).toContainText("openai");
    await expect(gpt.getByTestId("price-badge")).toHaveText("原价");
    await expect(gpt).toContainText("$1.00 /M");
    await expect(gpt).toContainText("1.00 /M pt");
    // Only the v1-billed components are shown: 输入 / 输出 / 缓存读, never 缓存写.
    await expect(gpt).toContainText("缓存读");
    await expect(gpt).not.toContainText("缓存写");
    await expect(gpt).toContainText("128,000");
    await expect(gpt).toContainText("4,096");
    await expect(gpt).toContainText("文本");

    const claude = grid.getByRole("group", { name: "claude-x", exact: true });
    await expect(claude).toContainText("anthropic");
    await expect(claude.getByTestId("price-badge")).toHaveText("折后价");
    await expect(claude).toContainText("$3.00 /M");
    await expect(claude).toContainText("4.50 /M pt");
    await expect(claude).toContainText("$15.00 /M");
    await expect(claude).toContainText("22.50 /M pt");

    const embed = grid.getByRole("group", { name: "embed-x", exact: true });
    await expect(embed.getByTestId("price-badge")).toHaveText("不扣预算");
    await expect(embed).toContainText("0.00 /M pt");
    await expect(embed).toContainText("向量");

    // No protocol badge anywhere (协议 is out of scope).
    await expect(page.getByText("协议")).toHaveCount(0);

    // No horizontal overflow on either viewport.
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
  });

  test("searches, filters by budget and toggles sort via the URL", async ({ page }) => {
    await gotoAuthenticated(page, "/models");
    const grid = page.getByTestId("models-grid");

    // Search capsule commits 300ms after typing stops (`router.replace`, cursor dropped).
    await page.getByRole("searchbox", { name: "搜索模型名称" }).fill("claude");
    await expect(page).toHaveURL(/\/models\?q=claude$/);
    await expect(grid.getByRole("group", { name: "claude-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "gpt-x", exact: true })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "清除筛选" })).toBeVisible();

    // Clear filters returns to the full list.
    await page.getByRole("button", { name: "清除筛选" }).click();
    await expect(page).toHaveURL(/\/models$/);
    await expect(grid.getByRole("group", { name: "gpt-x", exact: true })).toBeVisible();

    // Budget filter capsule: 不扣预算 → embed-x is shown, gpt-x/claude-x are not;
    // 扣预算 → gpt-x + claude-x are shown, embed-x is not.
    await selectCapsuleOption(
      page.locator("[aria-label='预算筛选']"),
      page.getByRole("menuitemradio", { name: "不扣预算", exact: true }),
    );
    await expect(page).toHaveURL(/budget=non_budget/);
    await expect(grid.getByRole("group", { name: "embed-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "gpt-x", exact: true })).toHaveCount(0);
    await expect(grid.getByRole("group", { name: "claude-x", exact: true })).toHaveCount(0);
    await selectCapsuleOption(
      page.locator("[aria-label='预算筛选']"),
      page.getByRole("menuitemradio", { name: "扣预算", exact: true }),
    );
    await expect(page).toHaveURL(/budget=budget/);
    await expect(grid.getByRole("group", { name: "gpt-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "claude-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "embed-x", exact: true })).toHaveCount(0);
    await selectCapsuleOption(
      page.locator("[aria-label='预算筛选']"),
      page.getByRole("menuitemradio", { name: "全部", exact: true }),
    );
    await expect(page).not.toHaveURL(/budget=/);
    await expect(grid.getByRole("group", { name: "embed-x", exact: true })).toBeVisible();

    // Sort toggle: 按价格 → input_price ascending (embed-x 0.10, gpt-x 1.00, claude-x 3.00).
    const sortGroup = page.getByRole("group", { name: "排序方式" });
    await expect(sortGroup.getByRole("button", { name: "按名称" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await sortGroup.getByRole("button", { name: "按价格" }).click();
    await expect(page).toHaveURL(/sort=price/);
    await expect(sortGroup.getByRole("button", { name: "按价格" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    const priceOrder = (await grid
      .getByRole("group")
      .evaluateAll((els) => els.map((el) => el.getAttribute("aria-label") ?? "")))
      .filter((name) => ["gpt-x", "claude-x", "embed-x"].includes(name));
    expect(priceOrder).toEqual(["embed-x", "gpt-x", "claude-x"]);

    // Back to 按名称 → sort param dropped; alphabetical (claude-x, embed-x, gpt-x).
    await sortGroup.getByRole("button", { name: "按名称" }).click();
    await expect(page).not.toHaveURL(/sort=/);
    const nameOrder = (await grid
      .getByRole("group")
      .evaluateAll((els) => els.map((el) => el.getAttribute("aria-label") ?? "")))
      .filter((name) => ["gpt-x", "claude-x", "embed-x"].includes(name));
    expect(nameOrder).toEqual(["claude-x", "embed-x", "gpt-x"]);

    // Search + budget + sort compose in the URL.
    await page.getByRole("searchbox", { name: "搜索模型名称" }).fill("x");
    await expect(page).toHaveURL(/q=x/);
    await selectCapsuleOption(
      page.locator("[aria-label='预算筛选']"),
      page.getByRole("menuitemradio", { name: "扣预算", exact: true }),
    );
    await sortGroup.getByRole("button", { name: "按价格" }).click();
    await expect(page).toHaveURL(/sort=price/);
    await expect(page).toHaveURL(/budget=budget/);
    await expect(page).toHaveURL(/q=x/);
    await expect(grid.getByRole("group", { name: "gpt-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "claude-x", exact: true })).toBeVisible();
    await expect(grid.getByRole("group", { name: "embed-x", exact: true })).toHaveCount(0);
  });

  test("shows the empty state for a search with no matches and clears it", async ({ page }) => {
    await gotoAuthenticated(page, "/models?q=no-such-model");
    await expect(page.getByText("没有符合条件的模型")).toBeVisible();
    await expect(page.getByTestId("models-grid")).toHaveCount(0);
    // Empty state's clear button restores the full list.
    await page.getByRole("main").getByRole("button", { name: "清除筛选" }).last().click();
    await expect(page).toHaveURL(/\/models$/);
    await expect(
      page.getByTestId("models-grid").getByRole("group", { name: "gpt-x", exact: true }),
    ).toBeVisible();
  });

  test("shows the inline error card with a copyable request_id and retry for an invalid cursor", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/models?cursor=not-a-valid-cursor");
    const alert = page.getByRole("main").locator("[data-slot='alert-root']");
    await expect(alert).toBeVisible();
    await expect(alert.locator("[data-testid='request-id']")).toHaveText(/^req_/);
    await expect(page.getByRole("button", { name: "重试" })).toBeVisible();
    await expect(page.getByTestId("models-grid")).toHaveCount(0);
  });

  test("stays Chinese-only and light-only even when the OS prefers dark mode", async ({
    browser,
  }) => {
    const context = await browser.newContext({
      colorScheme: "dark",
      viewport: { width: 390, height: 844 },
    });
    const page = await context.newPage();
    await gotoAuthenticated(page, "/models");
    await expect(page.getByTestId("models-grid")).toBeVisible();
    const html = await page.locator("html").evaluate((el) => ({
      lang: el.getAttribute("lang"),
      theme: el.getAttribute("data-theme"),
      dark: el.classList.contains("dark"),
      bg: getComputedStyle(document.body).backgroundColor,
      fg: getComputedStyle(document.body).color,
    }));
    expect(html).toEqual({
      lang: "zh-CN",
      theme: "light",
      dark: false,
      bg: "rgb(245, 245, 245)",
      fg: "rgb(24, 24, 27)",
    });
    await expect(page.getByRole("button", { name: /主题|深色|浅色|theme/i })).toHaveCount(0);
    await expect(page.getByRole("switch", { name: /主题|深色|theme/i })).toHaveCount(0);
    await context.close();
  });
});
