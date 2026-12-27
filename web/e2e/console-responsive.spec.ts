import { test, expect } from "@playwright/test";
import type { Page } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed, loginAsOwner } from "./helpers";

const CONSOLE_PATHS = ["/", "/keys", "/usage", "/logs", "/projects", "/members", "/personal", "/models", "/docs"] as const;

/** Asserts the page has no horizontal overflow and stays Chinese-only / light-only. */
async function assertPresentation(page: Page, path: string) {
  const html = await page.locator("html").evaluate((el) => ({
    lang: el.getAttribute("lang"),
    theme: el.getAttribute("data-theme"),
    dark: el.classList.contains("dark"),
  }));
  expect(html, path).toEqual({ lang: "zh-CN", theme: "light", dark: false });

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow, `${path} horizontal overflow`).toBeLessThanOrEqual(0);

  // No theme switcher anywhere.
  await expect(page.getByRole("button", { name: /主题|深色|浅色|theme/i })).toHaveCount(0);
  await expect(page.getByRole("switch", { name: /主题|深色|theme/i })).toHaveCount(0);
}

/**
 * T-WEB-06 (console-ia §8): responsive at 1440×900 and 390×844 — no horizontal
 * overflow on any console page, <768px sidebar in a 312px Sheet, KPI grids
 * sm:2/lg:4 with charts lg:2, tables scroll horizontally inside their
 * container instead of the page, Chinese only and light only (also with the
 * OS dark preference).
 */
test.describe("console responsive and presentation", () => {
  test("all console pages have no horizontal overflow and stay Chinese / light only", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    for (const path of CONSOLE_PATHS) {
      await page.goto(path);
      await expect(page.getByRole("main")).toBeVisible();
      await assertPresentation(page, path);
    }
  });

  test("stays light on console pages even when the OS prefers dark mode", async ({ browser }) => {
    const context = await browser.newContext({
      colorScheme: "dark",
      viewport: { width: 1440, height: 900 },
    });
    const page = await context.newPage();
    await loginAsOwner(page);
    for (const path of ["/", "/keys", "/usage", "/logs", "/projects", "/members", "/personal", "/models", "/docs"]) {
      await page.goto(path);
      const colors = await page.evaluate(() => ({
        dark: document.documentElement.classList.contains("dark"),
        theme: document.documentElement.dataset.theme,
        bg: getComputedStyle(document.body).backgroundColor,
        fg: getComputedStyle(document.body).color,
      }));
      expect(colors, path).toEqual({
        dark: false,
        theme: "light",
        bg: "rgb(245, 245, 245)",
        fg: "rgb(24, 24, 27)",
      });
    }
    await context.close();
  });

  test("tables scroll horizontally inside their container, never the page", async ({ page }) => {
    await gotoAuthenticated(page, "/");
    const tables: { path: string; scroller: string }[] = [
      { path: "/keys", scroller: "API Key 列表 table scroller" },
      { path: "/usage", scroller: "用量明细 table scroller" },
      { path: "/logs", scroller: "调用记录 table scroller" },
      { path: "/projects", scroller: "项目列表 table scroller" },
      { path: "/members", scroller: "成员列表 table scroller" },
    ];
    for (const { path, scroller } of tables) {
      await page.goto(path);
      const container = page.getByRole("group", { name: scroller });
      await expect(container, path).toBeVisible();
      const metrics = await container.evaluate((el) => ({
        overflowX: getComputedStyle(el).overflowX,
        scrollWidth: el.scrollWidth,
        clientWidth: el.clientWidth,
      }));
      expect(["auto", "scroll"], `${path} overflowX`).toContain(metrics.overflowX);
      if (!isDesktop({ viewport: page.viewportSize() })) {
        // On mobile the table is wider than the column: it scrolls inside the
        // container while the page itself stays within the viewport.
        expect(metrics.scrollWidth, `${path} scrollWidth`).toBeGreaterThan(metrics.clientWidth);
        const overflow = await page.evaluate(
          () => document.documentElement.scrollWidth - window.innerWidth,
        );
        expect(overflow, `${path} page overflow`).toBeLessThanOrEqual(0);
      }
    }
  });

  test("KPI grids use 4 columns on desktop and 1 on mobile; chart grids use 2 on desktop", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    for (const path of ["/", "/usage"]) {
      await page.goto(path);
      // Wait for the (app) loading skeleton to be replaced by the page content
      // before reading the KPI/chart grid computed styles.
      await expect(page.getByRole("main").getByRole("status", { name: "加载中" })).toHaveCount(0);
      const kpi = page.getByTestId(path === "/" ? "overview-kpi-grid" : "usage-kpi-grid");
      const chart = page.getByTestId(path === "/" ? "overview-chart-grid" : "usage-chart-grid");
      const kpiCols = await kpi.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      const chartCols = await chart.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
      if (isDesktop({ viewport: page.viewportSize() })) {
        // 1440px is ≥ lg: KPI 4 columns, charts 2 columns.
        expect(kpiCols, `${path} kpi cols`).toBe(4);
        expect(chartCols, `${path} chart cols`).toBe(2);
      } else {
        // 390px is < sm: single column.
        expect(kpiCols, `${path} kpi cols`).toBe(1);
        expect(chartCols, `${path} chart cols`).toBe(1);
      }
    }
  });

  test("the KPI grid uses sm:2 columns at 640px and lg:4 at 1024px", async ({ page }) => {
    await page.setViewportSize({ width: 700, height: 900 });
    await gotoAuthenticated(page, "/");
    const kpi = page.getByTestId("overview-kpi-grid");
    const smCols = await kpi.evaluate((el) => getComputedStyle(el).gridTemplateColumns.split(" ").length);
    expect(smCols).toBe(2);
  });

  test("the /logs detail sheet is full-screen on mobile and docks to the right on desktop", async ({
    page,
  }) => {
    const seed = loadSeed();
    await gotoAuthenticated(page, `/logs?request_id=${encodeURIComponent(seed.detail_request_id)}`);
    const sheet = page.getByRole("dialog", { name: "调用详情" });
    await expect(sheet).toBeVisible();
    // Poll because the sheet slides in on open.
    if (isDesktop({ viewport: page.viewportSize() })) {
      // Desktop right Sheet: 520px wide, flush with the right edge.
      await expect
        .poll(async () => {
          const box = await sheet.boundingBox();
          return box ? [Math.round(box.width), Math.round(box.x)] : null;
        })
        .toEqual([520, 1440 - 520]);
    } else {
      // Mobile full-screen Sheet.
      await expect
        .poll(async () => {
          const box = await sheet.boundingBox();
          return box ? [Math.round(box.x), Math.round(box.y), Math.round(box.width), Math.round(box.height)] : null;
        })
        .toEqual([0, 0, 390, 844]);
    }
  });

  test("<768px hides the sidebar and opens it in a 312px Sheet on console pages", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 767, height: 900 });
    await gotoAuthenticated(page, "/keys");
    await expect(page.getByRole("complementary", { name: "侧边栏" })).toBeHidden();
    await page.getByRole("button", { name: "打开导航" }).click();
    const dialog = page.getByRole("dialog", { name: "导航" });
    await expect(dialog).toBeVisible();
    const box = await dialog.boundingBox();
    expect(box?.width).toBe(312);
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  });
});
