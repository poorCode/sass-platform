import { test, expect, type Page } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loginAsOwner } from "./helpers";

async function containerMetrics(page: Page) {
  const container = page.getByRole("region", { name: "页面内容" });
  return container.evaluate((el) => {
    const rect = el.getBoundingClientRect();
    const style = getComputedStyle(el);
    return {
      left: rect.left,
      right: rect.right,
      top: rect.top,
      width: rect.width,
      paddingLeft: style.paddingLeft,
      paddingRight: style.paddingRight,
      paddingTop: style.paddingTop,
      paddingBottom: style.paddingBottom,
      gap: style.rowGap,
      maxWidth: style.maxWidth,
    };
  });
}

test.describe("Page Container geometry (desktop 1440×900)", () => {
  test.skip(({ viewport }) => !isDesktop({ viewport }), "desktop layout");

  test("the wide Overview container is 1160px with 20px side, 16px top, 40px bottom padding", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    const m = await containerMetrics(page);

    // Wrapper spans the 1200px main column; 20px padding leaves 1160px of content.
    expect(m.width, "wrapper width").toBe(1200);
    expect(m.left, "wrapper left").toBe(240);
    expect(m.maxWidth).toBe("1280px");
    expect(m.paddingLeft).toBe("20px");
    expect(m.paddingRight).toBe("20px");
    expect(m.paddingTop).toBe("16px");
    expect(m.paddingBottom).toBe("40px");
    expect(m.width - 40, "content width").toBe(1160);
    expect(m.gap, "block gap").toBe("16px");
  });

  test("routes render content in main without an h1 (the h1 lives in the header)", async ({
    page,
  }) => {
    await loginAsOwner(page);
    for (const path of ["/", "/keys", "/docs"]) {
      await page.goto(path);
      // The (app) route loading skeleton (loading.tsx) streams in first; wait
      // for it to be replaced by the page content.
      await expect(page.getByRole("main").getByRole("status", { name: "加载中" })).toHaveCount(0);
      const mainText = await page.getByRole("main").innerText();
      expect(mainText.trim()).not.toBe("");
      await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveCount(0);
    }
  });
});

test.describe("list page widths match the 调用记录 container (desktop 1440×900)", () => {
  test.skip(({ viewport }) => !isDesktop({ viewport }), "desktop layout");

  test("/projects and /members use the same wide container as /logs", async ({ page }) => {
    await loginAsOwner(page);
    const widths: Record<string, number> = {};
    for (const path of ["/logs", "/projects", "/members"]) {
      await page.goto(path);
      // The (app) route loading skeleton streams in first; wait for content.
      await expect(page.getByRole("main").getByRole("status", { name: "加载中" })).toHaveCount(0);
      const m = await containerMetrics(page);
      expect(m.maxWidth, `${path} max-width`).toBe("1280px");
      widths[path] = m.width;
    }
    expect(widths["/projects"], "/projects width").toBe(widths["/logs"]);
    expect(widths["/members"], "/members width").toBe(widths["/logs"]);
    expect(widths["/logs"]).toBe(1200);
  });
});

test.describe("Page Container geometry (mobile 390×844)", () => {
  test.skip(({ viewport }) => isDesktop({ viewport }), "mobile layout");

  test("containers are full width with 20px side, 16px top and 40px bottom padding", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    const m = await containerMetrics(page);
    expect(m.width, "wrapper width").toBe(390);
    expect(m.left).toBe(0);
    expect(m.paddingLeft).toBe("20px");
    expect(m.paddingRight).toBe("20px");
    expect(m.paddingTop).toBe("16px");
    expect(m.paddingBottom).toBe("40px");
    // 390 − 40 = 350px of content.
    expect(m.width - 40).toBe(350);
    expect(m.gap).toBe("16px");
  });
});
