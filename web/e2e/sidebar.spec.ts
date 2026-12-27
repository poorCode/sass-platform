import { test, expect } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed, login, tint } from "./helpers";

// The desktop sidebar only exists at >768px (Tailwind `md`).
test.skip(({ viewport }) => !isDesktop({ viewport }), "desktop sidebar");

const MAIN_NAV_LABELS = ["概览", "APIKey", "用量", "调用记录", "项目", "成员", "个人额度", "模型价格"];

test.describe("sidebar (desktop)", () => {
  test("is 240px wide with the same #f5f5f5 background as the page", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    const metrics = await sidebar.evaluate((el) => {
      const style = getComputedStyle(el);
      return {
        width: el.getBoundingClientRect().width,
        height: el.getBoundingClientRect().height,
        background: style.backgroundColor,
      };
    });

    expect(metrics.width).toBe(240);
    expect(metrics.height).toBe(900);
    expect(metrics.background).toBe("rgb(245, 245, 245)");
  });

  test("shows the real User Block: 36px accent-tinted initials avatar, email, role badge and current org", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    const seed = loadSeed();

    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    const initials = seed.owner.email.slice(0, 1).toUpperCase();
    const avatar = sidebar.getByText(initials, { exact: true });
    await expect(avatar).toBeVisible();
    // Accent-soft initials avatar: a translucent accent-blue tint, not transparent.
    const fill = await tint(avatar, [245, 245, 245]);
    expect(fill.raw).not.toBe("rgba(0, 0, 0, 0)");
    expect(fill.b, "avatar is accent-tinted").toBeGreaterThan(fill.r + 20);

    const avatarRoot = await avatar.locator("xpath=..").boundingBox();
    expect(avatarRoot?.width).toBe(36);
    expect(avatarRoot?.height).toBe(36);

    await expect(sidebar.getByText(seed.owner.email, { exact: true })).toBeVisible();
    await expect(sidebar.getByText("所有者", { exact: true })).toBeVisible();
    await expect(sidebar.getByText(seed.org_name, { exact: true })).toBeVisible();

    // The User Block opens a dropdown menu (switch org / members / logout).
    const trigger = sidebar.getByRole("button", { name: new RegExp(seed.owner.email) });
    await expect(trigger).toHaveAttribute("aria-haspopup", "true");
  });

  test("lists the main group in Route Config order and the footer group with docs + logout", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const mainNav = page.getByRole("navigation", { name: "主导航" });
    const mainLabels = await mainNav.getByRole("link").allTextContents();
    expect(mainLabels.map((text) => text.replace(/\s+/g, ""))).toEqual(MAIN_NAV_LABELS);

    const account = page.getByRole("navigation", { name: "Account" });
    await expect(account.getByRole("link", { name: "接入文档", exact: true })).toBeVisible();
    await expect(account.getByRole("button", { name: "退出登录", exact: true })).toBeVisible();
  });

  test("User Block dropdown switches organization and returns to the overview", async ({
    page,
  }) => {
    const seed = loadSeed();
    // The switcher is admin in the main org and developer in the second org,
    // so switching never mutates the Owner's default org for other specs.
    await login(page, seed.switcher);
    await page.goto("/keys");

    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    await expect(sidebar.getByRole("button", { name: /管理员/ })).toBeVisible();
    await sidebar.getByRole("button", { name: new RegExp(seed.switcher.email) }).click();
    const menu = page.getByRole("menu");
    await expect(menu).toBeVisible();
    await expect(menu.getByRole("menuitem", { name: /成员与设置/ })).toBeVisible();
    await expect(menu.getByRole("menuitem", { name: /退出登录/ })).toBeVisible();

    const switchItem = menu.getByRole("menuitem", { name: new RegExp(seed.other_org_name) });
    await expect(switchItem).toBeVisible();
    await switchItem.click();

    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
    // The session switched org: the User Block shows the other org and the
    // switcher's role there (developer).
    await expect(
      sidebar.getByRole("button", { name: new RegExp(seed.other_org_name) }),
    ).toBeVisible();
    await expect(sidebar.getByRole("button", { name: /开发者/ })).toBeVisible();
  });

  test("Logout action ends the session and redirects to /login", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const account = page.getByRole("navigation", { name: "Account" });
    await account.getByRole("button", { name: "退出登录", exact: true }).click();

    await expect(page).toHaveURL(/\/login$/);
    await expect(page.getByRole("heading", { name: "登录" })).toBeVisible();

    // Visiting an (app) route afterwards redirects back to /login.
    await page.goto("/keys");
    await expect(page).toHaveURL(/\/login$/);
  });

  test("nav rows are 36px tall, 216px wide with 12px side margin and 16px radius", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const row = page.getByRole("link", { name: "概览", exact: true });
    const metrics = await row.evaluate((el) => {
      const rect = el.getBoundingClientRect();
      const style = getComputedStyle(el);
      return {
        height: rect.height,
        width: rect.width,
        left: rect.left,
        radius: style.borderRadius,
        fontSize: style.fontSize,
        fontWeight: style.fontWeight,
      };
    });

    expect(metrics.height).toBe(36);
    expect(metrics.width).toBe(216);
    expect(metrics.left).toBe(12);
    expect(metrics.radius).toBe("16px");
    expect(metrics.fontSize).toBe("14px");
    expect(metrics.fontWeight).toBe("500");
  });

  test("active row is highlighted #ebebec and marked current on /", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const overviewLink = page.getByRole("link", { name: "概览", exact: true });
    await expect(overviewLink).toHaveAttribute("aria-current", "page");
    await expect
      .poll(async () => overviewLink.evaluate((el) => getComputedStyle(el).backgroundColor))
      .toBe("rgb(235, 235, 236)");
  });

  test("nav rows are keyboard focusable with a visible accent focus ring", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    // Tab through the shell controls (User Block trigger first, then the nav
    // rows) until the 概览 link has focus.
    let focusedHref: string | null = null;
    for (let i = 0; i < 10; i++) {
      await page.keyboard.press("Tab");
      focusedHref = await page.evaluate(() => {
        const el = document.activeElement;
        return el instanceof HTMLAnchorElement ? el.getAttribute("href") : null;
      });
      if (focusedHref === "/") break;
    }
    expect(focusedHref).toBe("/");

    const ring = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement;
      const style = getComputedStyle(el);
      return { boxShadow: style.boxShadow, outlineStyle: style.outlineStyle };
    });
    expect(ring.boxShadow).not.toBe("none");
    expect(ring.boxShadow).toContain("rgb(4, 133, 247)");
  });

  test("h1 sits at the position next to the 32px sidebar trigger", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const trigger = page.getByRole("button", { name: "切换侧边栏" });
    const triggerBox = await trigger.boundingBox();
    expect(triggerBox).not.toBeNull();
    expect(triggerBox?.x).toBe(256);
    expect(triggerBox?.width).toBe(32);
    expect(triggerBox?.height).toBe(32);

    const heading = page.getByRole("heading", { level: 1 });
    const headingBox = await heading.boundingBox();
    expect(headingBox?.x).toBe(304);

    const headerBox = await page.getByRole("banner").boundingBox();
    expect(headerBox?.x).toBe(240);
    expect(headerBox?.width).toBe(1200);

    const mainBox = await page.getByRole("main").boundingBox();
    expect(mainBox?.x).toBe(240);
  });
});
test.describe("sidebar footer and sticky header (desktop)", () => {
  test("header stays at the top when the page scrolls", async ({ page }) => {
    await gotoAuthenticated(page, "/");
    await page.evaluate(() => {
      const filler = document.createElement("div");
      filler.style.height = "2000px";
      document.querySelector("main")?.appendChild(filler);
      window.scrollTo(0, 500);
    });

    const headerBox = (await page.getByRole("banner").boundingBox())!;
    expect(headerBox.y).toBe(0);
  });

  test("when collapsed, the Page Container fills the viewport (1280px max)", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");
    const container = page.getByRole("region", { name: "页面内容" });

    expect((await container.boundingBox())?.width).toBe(1200);

    await page.getByRole("button", { name: "切换侧边栏" }).click();
    await expect
      .poll(async () => (await container.boundingBox())?.width, { timeout: 2000 })
      .toBe(1280);
    await expect
      .poll(async () => (await container.boundingBox())?.x, { timeout: 2000 })
      .toBe(80);
  });

  test("header trigger is a 32px ghost icon button at the left edge", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const trigger = page.getByRole("button", { name: "切换侧边栏" });
    const style = await trigger.evaluate((el) => {
      const s = getComputedStyle(el);
      return {
        width: el.getBoundingClientRect().width,
        height: el.getBoundingClientRect().height,
        background: s.backgroundColor,
        color: s.color,
      };
    });

    expect(style.width).toBe(32);
    expect(style.height).toBe(32);
    expect(style.background).toBe("rgba(0, 0, 0, 0)");
  });

  test("header has no Search, Notifications or Invite controls", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const header = page.getByRole("banner");
    for (const name of ["Search", "Notifications", "Invite"]) {
      await expect(header.getByRole("button", { name })).toHaveCount(0);
    }
    // Routes without the Project selector keep the 32px sidebar trigger and
    // the theme toggle in the header.
    const trigger = header.getByRole("button", { name: "切换侧边栏" });
    const box = (await trigger.boundingBox())!;
    expect(box).toMatchObject({ x: 256, width: 32, height: 32 });
    await expect(header.getByRole("button", { name: "切换主题" })).toBeVisible();
  });

  test("theme toggle switches light/dark and persists across reloads", async ({ page }) => {
    await gotoAuthenticated(page, "/");
    const html = page.locator("html");
    await expect(html).toHaveClass(/light/);

    await page.getByRole("banner").getByRole("button", { name: "切换主题" }).click();
    await expect(html).toHaveClass(/dark/);
    await expect(html).toHaveAttribute("data-theme", "dark");

    // Persisted in localStorage by next-themes: a reload keeps the choice.
    await page.reload();
    await expect(page.locator("html")).toHaveClass(/dark/);

    await page.getByRole("banner").getByRole("button", { name: "切换主题" }).click();
    await expect(page.locator("html")).toHaveClass(/light/);
  });
});
