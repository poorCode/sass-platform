import { test, expect } from "@playwright/test";
import { tint } from "./helpers";

// The desktop sidebar only exists at >768px (Tailwind `md`).
test.skip(({ viewport }) => (viewport?.width ?? 1440) < 768, "desktop sidebar");

test.describe("sidebar (desktop)", () => {
  test("is 240px wide with the same #f5f5f5 background as the page", async ({
    page,
  }) => {
    await page.goto("/");

    const sidebar = page.getByRole("complementary", { name: "Sidebar" });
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

  test("shows the Template User block with a 36px U initials avatar; user block is not clickable", async ({
    page,
  }) => {
    await page.goto("/");

    const sidebar = page.getByRole("complementary", { name: "Sidebar" });
    const avatar = sidebar.getByText("U", { exact: true });
    await expect(avatar).toBeVisible();
    // Accent-soft initials avatar: a translucent accent-blue tint, not transparent.
    const fill = await tint(avatar, [245, 245, 245]);
    expect(fill.raw).not.toBe("rgba(0, 0, 0, 0)");
    expect(fill.b, "U avatar is accent-tinted").toBeGreaterThan(fill.r + 20);

    const avatarBox = await avatar.boundingBox();
    const avatarRoot = await avatar.locator("xpath=..").boundingBox();
    expect(avatarRoot?.width).toBe(36);
    expect(avatarRoot?.height).toBe(36);
    expect(avatarBox).not.toBeNull();

    await expect(sidebar.getByText("User", { exact: true })).toBeVisible();
    await expect(sidebar.getByText("Admin", { exact: true })).toBeVisible();

    // No interactive element wraps the user block.
    const clickable = sidebar.locator("a, button, [role='button']").filter({
      hasText: /User|Admin|^U$/,
    });
    await expect(clickable).toHaveCount(0);
  });

  test("lists the main group in Route Config order and omits the empty footer group", async ({
    page,
  }) => {
    await page.goto("/");

    const mainNav = page.getByRole("navigation", { name: "主导航" });
    const mainLabels = await mainNav.getByRole("link").allTextContents();
    expect(mainLabels.map((text) => text.replace(/\s+/g, ""))).toEqual(["概览"]);

    // The default Route Config has no footer items, so no Account nav renders.
    await expect(page.getByRole("navigation", { name: "Account" })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "Log out" })).toHaveCount(0);
  });

  test("nav rows are 36px tall, 216px wide with 12px side margin and 16px radius", async ({
    page,
  }) => {
    await page.goto("/");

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
    await page.goto("/");

    const overviewLink = page.getByRole("link", { name: "概览", exact: true });
    await expect(overviewLink).toHaveAttribute("aria-current", "page");
    await expect
      .poll(async () => overviewLink.evaluate((el) => getComputedStyle(el).backgroundColor))
      .toBe("rgb(235, 235, 236)");
  });

  test("nav rows are keyboard focusable with a visible accent focus ring", async ({
    page,
  }) => {
    await page.goto("/");

    await page.keyboard.press("Tab");
    const focused = page.locator(":focus");
    await expect(focused).toHaveAttribute("href", "/");

    const ring = await focused.evaluate((el) => {
      const style = getComputedStyle(el);
      return { boxShadow: style.boxShadow, outlineStyle: style.outlineStyle };
    });
    expect(ring.boxShadow).not.toBe("none");
    expect(ring.boxShadow).toContain("rgb(4, 133, 247)");

  });

  test("h1 sits at the position next to the 32px sidebar trigger", async ({ page }) => {
    await page.goto("/");

    const trigger = page.getByRole("button", { name: "Toggle sidebar" });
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
  test.skip(({ viewport }) => (viewport?.width ?? 1440) < 768, "desktop sidebar");

  test("header stays at the top when the page scrolls", async ({ page }) => {
    await page.goto("/");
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
    await page.goto("/");
    const container = page.getByRole("region", { name: "Page content" });

    expect((await container.boundingBox())?.width).toBe(1200);

    await page.getByRole("button", { name: "Toggle sidebar" }).click();
    await expect
      .poll(async () => (await container.boundingBox())?.width, { timeout: 2000 })
      .toBe(1280);
    await expect
      .poll(async () => (await container.boundingBox())?.x, { timeout: 2000 })
      .toBe(80);
  });

  test("header trigger is a 32px ghost icon button at the left edge", async ({ page }) => {
    await page.goto("/");

    const trigger = page.getByRole("button", { name: "Toggle sidebar" });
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

  test("header has no right-side controls (no Search, Notifications or Invite)", async ({
    page,
  }) => {
    await page.goto("/");

    const header = page.getByRole("banner");
    for (const name of ["Search", "Notifications", "Invite"]) {
      await expect(header.getByRole("button", { name })).toHaveCount(0);
    }
    // Only the 32px sidebar trigger remains in the header.
    const buttons = header.getByRole("button");
    await expect(buttons).toHaveCount(1);
    const box = (await buttons.first().boundingBox())!;
    expect(box).toMatchObject({ x: 256, width: 32, height: 32 });
  });

  test("no theme toggle exists anywhere (light only)", async ({ page }) => {
    await page.goto("/");

    const toggles = page.getByRole("button", { name: /theme|dark|light/i });
    await expect(toggles).toHaveCount(0);
    expect(
      await page.locator("html").evaluate((el) => el.classList.contains("dark")),
    ).toBe(false);
  });
});
