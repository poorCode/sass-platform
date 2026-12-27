import { test, expect } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed } from "./helpers";

const MAIN_NAV_LABELS = ["概览", "APIKey", "用量", "调用记录", "项目", "成员", "个人额度", "模型价格"];

test.describe("desktop sidebar collapse", () => {
  test.skip(({ viewport }) => !isDesktop({ viewport }), "desktop only");

  test("collapses off-canvas and restores, with the main column filling the viewport", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    const trigger = page.getByRole("button", { name: "切换侧边栏" });
    const header = page.getByRole("banner");

    await expect(sidebar).toBeVisible();
    expect((await sidebar.boundingBox())?.x).toBe(0);
    expect((await header.boundingBox())?.x).toBe(240);

    // Collapse: aside slides out to x=-240, header fills from x=0, trigger moves to x=16.
    await trigger.click();
    await expect
      .poll(async () => (await sidebar.boundingBox())?.x, { timeout: 2000 })
      .toBe(-240);
    await expect.poll(async () => (await header.boundingBox())?.x).toBe(0);
    await expect.poll(async () => (await header.boundingBox())?.width).toBe(1440);
    await expect.poll(async () => (await trigger.boundingBox())?.x).toBe(16);
    await expect(trigger).toHaveAttribute("aria-expanded", "false");

    // The sidebar is off-canvas: inert to pointer and keyboard, no hover-peek.
    await expect(sidebar).toHaveAttribute("inert", "");

    // No hover-peek: moving the mouse to the left edge keeps it collapsed.
    await page.mouse.move(2, 450);
    await page.waitForTimeout(400);
    expect((await sidebar.boundingBox())?.x).toBe(-240);

    // Restore.
    await trigger.click();
    await expect
      .poll(async () => (await sidebar.boundingBox())?.x, { timeout: 2000 })
      .toBe(0);
    await expect.poll(async () => (await header.boundingBox())?.x).toBe(240);
    await expect(trigger).toHaveAttribute("aria-expanded", "true");
  });
});

test.describe("md breakpoint (768px)", () => {
  test("desktop sidebar is shown at 768px and the desktop trigger is available", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 768, height: 900 });
    await gotoAuthenticated(page, "/");

    await expect(page.getByRole("complementary", { name: "侧边栏" })).toBeVisible();
    await expect(page.getByRole("button", { name: "切换侧边栏" })).toBeVisible();
    await expect(page.getByRole("button", { name: "打开导航" })).toBeHidden();
  });

  test("at 767px the sidebar is hidden and the Open navigation button appears", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 767, height: 900 });
    await gotoAuthenticated(page, "/");

    await expect(page.getByRole("complementary", { name: "侧边栏" })).toBeHidden();
    await expect(page.getByRole("button", { name: "打开导航" })).toBeVisible();
    await expect(page.getByRole("button", { name: "切换侧边栏" })).toBeHidden();
  });
});

test.describe("mobile navigation drawer", () => {
  test.skip(({ viewport }) => isDesktop({ viewport }), "mobile only");

  test("sidebar is hidden and an Open navigation button appears in the header", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const sidebar = page.getByRole("complementary", { name: "侧边栏" });
    await expect(sidebar).toBeHidden();
    await expect(page.getByRole("button", { name: "切换侧边栏" })).toBeHidden();

    const openButton = page.getByRole("button", { name: "打开导航" });
    await expect(openButton).toBeVisible();
  });

  test("opens a 312px left sheet with a blurred backdrop", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    await page.getByRole("button", { name: "打开导航" }).click();

    const dialog = page.getByRole("dialog", { name: "导航" });
    await expect(dialog).toBeVisible();

    await expect.poll(async () => (await dialog.boundingBox())?.x).toBe(0);
    const box = await dialog.boundingBox();
    expect(box?.width).toBe(312);
    expect(box?.height).toBe(844);

    // The sheet carries the same User Block (real seeded owner + org) and the
    // Route Config navigation.
    const seed = loadSeed();
    await expect(dialog.getByText(seed.owner.email, { exact: true })).toBeVisible();
    await expect(dialog.getByText("所有者", { exact: true })).toBeVisible();
    await expect(dialog.getByText(seed.org_name, { exact: true })).toBeVisible();
    const labels = await dialog
      .getByRole("navigation", { name: "主导航" })
      .getByRole("link")
      .allTextContents();
    expect(labels.map((text) => text.replace(/\s+/g, ""))).toEqual(MAIN_NAV_LABELS);
    // Footer group: 接入文档 link + 退出登录 action.
    const account = dialog.getByRole("navigation", { name: "Account" });
    await expect(account.getByRole("link", { name: "接入文档", exact: true })).toBeVisible();
    await expect(account.getByRole("button", { name: "退出登录", exact: true })).toBeVisible();

    // Backdrop is blurred.
    // HeroUI Sheet's blurred backdrop has no public role; its slot is the only hook.
    const backdrop = page.locator("[data-slot='sheet-backdrop']");
    await expect(backdrop).toBeVisible();
    const blur = await backdrop.evaluate((el) => getComputedStyle(el).backdropFilter);
    expect(blur).toContain("blur");
  });

  test("closes when a nav row is activated", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    await page.getByRole("button", { name: "打开导航" }).click();
    const dialog = page.getByRole("dialog", { name: "导航" });
    await expect(dialog).toBeVisible();

    const overviewLink = dialog.getByRole("link", { name: "概览", exact: true });
    await expect(overviewLink).toHaveAttribute("aria-current", "page");
    // Activate via keyboard: the drawer closes on activation, detaching the link
    // mid-click, which makes a pointer click race the close animation.
    await overviewLink.focus();
    await page.keyboard.press("Enter");

    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("概览");
    await expect(dialog).toBeHidden();
  });

  test("closes on outside click", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    await page.getByRole("button", { name: "打开导航" }).click();
    const dialog = page.getByRole("dialog", { name: "导航" });
    await expect(dialog).toBeVisible();

    await page.mouse.click(370, 400);

    await expect(dialog).toBeHidden();
  });

  test("closes on Escape", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    await page.getByRole("button", { name: "打开导航" }).click();
    const dialog = page.getByRole("dialog", { name: "导航" });
    await expect(dialog).toBeVisible();

    await page.keyboard.press("Escape");

    await expect(dialog).toBeHidden();
  });

  test("header keeps the h1 and shows the mobile menu button", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const header = page.getByRole("banner");
    await expect(header.getByRole("heading", { level: 1 })).toHaveText("概览");
    await expect(header.getByRole("button", { name: "打开导航" })).toBeVisible();
  });

  test("page has no horizontal overflow on mobile", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth - window.innerWidth,
    );
    expect(overflow).toBeLessThanOrEqual(0);
  });
});
