// T-WEB-03: shell guard / document title / active nav state / 404.
import { test, expect } from "@playwright/test";
import { gotoAuthenticated, isDesktop, loadSeed, loginAsOwner, selectOption } from "./helpers";
import { ROUTES } from "./routes";

test.describe("authenticated shell routes", () => {
  for (const route of ROUTES) {
    test(`route ${route.path} renders its heading, document title and active nav state`, async ({
      page,
    }) => {
      await gotoAuthenticated(page, route.path);

      const header = page.getByRole("banner");
      await expect(header.getByRole("heading", { level: 1 })).toHaveText(route.heading);
      await expect(page).toHaveTitle(route.documentTitle);
      // The h1 lives in the header; main content never carries one.
      await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveCount(0);

      // The current route's sidebar link is highlighted as current.
      if (!isDesktop({ viewport: page.viewportSize() })) {
        await page.getByRole("button", { name: "打开导航" }).click();
      }
      const nav = page.getByRole("navigation", {
        name: route.navGroup === "main" ? "主导航" : "Account",
      });
      await expect(nav.getByRole("link", { name: route.navLabel, exact: true })).toHaveAttribute(
        "aria-current",
        "page",
      );
    });
  }
});

test.describe("shared shell", () => {
  test("header shows the route h1 and navigation button without template leftovers (no Search, Notifications or Invite)", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const header = page.getByRole("banner");
    await expect(header.getByRole("heading", { level: 1 })).toHaveText("概览");
    for (const name of ["Search", "Notifications", "Invite"]) {
      await expect(header.getByRole("button", { name })).toHaveCount(0);
    }
    // Routes without a project selector keep the sidebar toggle (desktop) /
    // Open navigation button (mobile) plus the theme toggle.
    await expect(header.getByRole("button", { name: "切换主题" })).toHaveCount(1);
    await expect(header.getByRole("button")).toHaveCount(2);
  });

  test("header shows the Project selector on /keys, /usage and /logs only", async ({ page }) => {
    await loginAsOwner(page);
    const seed = loadSeed();
    for (const path of ["/keys", "/usage", "/logs"]) {
      await page.goto(path);
      const selector = page.getByRole("banner").locator("[data-slot='select-trigger']");
      await expect(selector, path).toBeVisible();
      // The selector defaults to the earliest created active project of the
      // Organization (console-ia §3) — the seeded main project.
      await expect(selector, path).toContainText(seed.project.name);
    }
    // Choosing the second active project writes ?project=<id> to the URL
    // (the URL drives server-side fetching; console-ia §3).
    await page.goto("/keys");
    const selector = page.getByRole("banner").locator("[data-slot='select-trigger']");
    await expect(selector).toContainText(seed.project.name);
    await selectOption(selector, page.getByRole("option", { name: seed.second_project.name }));
    await expect(page).toHaveURL(new RegExp(`/keys\\?project=${seed.second_project.id}$`));
    await expect(selector).toContainText(seed.second_project.name);

    await page.goto("/projects");
    await expect(page.getByRole("banner").locator("[data-slot='select-trigger']")).toHaveCount(0);
  });

  test("header is 64px, sticky and opaque #f5f5f5 with no border or shadow", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const header = page.getByRole("banner");
    const metrics = await header.evaluate((el) => {
      const style = getComputedStyle(el);
      return {
        position: style.position,
        top: style.top,
        height: el.getBoundingClientRect().height,
        backgroundColor: style.backgroundColor,
        boxShadow: style.boxShadow,
        borderTopWidth: style.borderTopWidth,
        borderBottomWidth: style.borderBottomWidth,
        borderLeftWidth: style.borderLeftWidth,
        borderRightWidth: style.borderRightWidth,
      };
    });

    expect(metrics.position).toBe("sticky");
    expect(metrics.top).toBe("0px");
    expect(metrics.height).toBe(64);
    expect(metrics.backgroundColor).toBe("rgb(245, 245, 245)");
    expect(metrics.boxShadow).toBe("none");
    expect(metrics.borderTopWidth).toBe("0px");
    expect(metrics.borderBottomWidth).toBe("0px");
    expect(metrics.borderLeftWidth).toBe("0px");
    expect(metrics.borderRightWidth).toBe("0px");
  });

  test("follows the OS dark preference by default (next-themes on <html>)", async ({ browser }) => {
    const context = await browser.newContext({ colorScheme: "dark" });
    const page = await context.newPage();
    await page.goto("/login");

    await expect(page.locator("html")).toHaveClass(/dark/);
    const colors = await page.evaluate(() => ({
      bg: getComputedStyle(document.body).backgroundColor,
      fg: getComputedStyle(document.body).color,
      dark: document.documentElement.classList.contains("dark"),
      theme: document.documentElement.dataset.theme,
    }));
    expect(colors).toEqual({
      bg: "rgb(15, 15, 17)",
      fg: "rgb(250, 250, 250)",
      dark: true,
      theme: "dark",
    });
    await context.close();
  });

  test("hovering header controls shows no global tooltip", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const header = page.getByRole("banner");
    const buttons = header.getByRole("button");
    await expect(buttons).toHaveCount(2);
    await buttons.first().hover();
    await page.waitForTimeout(300);
    await expect(page.getByRole("tooltip")).toHaveCount(0);
  });

  test("page uses the system sans stack on a #f5f5f5 background", async ({ page }) => {
    await gotoAuthenticated(page, "/");

    const app = await page.evaluate(() => {
      const html = getComputedStyle(document.documentElement);
      const body = getComputedStyle(document.body);
      return {
        bg: body.backgroundColor,
        htmlBg: html.backgroundColor,
        font: body.fontFamily,
        fontVar: getComputedStyle(document.documentElement)
          .getPropertyValue("--font-sans")
          .trim(),
        color: body.color,
        darkClass: document.documentElement.classList.contains("dark"),
        theme: document.documentElement.dataset.theme,
      };
    });

    expect(app.bg).toBe("rgb(245, 245, 245)");
    expect(app.htmlBg).toBe("rgb(245, 245, 245)");
    expect(app.color).toBe("rgb(24, 24, 27)");
    expect(app.darkClass).toBe(false);
    expect(app.theme).toBe("light");
    // Chromium resolves BlinkMacSystemFont to system-ui on macOS but keeps it
    // literally on Linux, so compare the stack with that slot normalised.
    expect(app.font.replace(/BlinkMacSystemFont|"system-ui"/g, "<system>")).toBe(
      '-apple-system, <system>, "Segoe UI", Roboto, "Helvetica Neue", "Noto Sans", Arial, sans-serif',
    );
    expect(app.fontVar).toContain("BlinkMacSystemFont");
  });

  test("token variables resolve to the template's light colour values", async ({
    page,
  }) => {
    await gotoAuthenticated(page, "/");

    const tokens = await page.evaluate(() => {
      const probe = (name: string) => {
        const el = document.createElement("div");
        el.style.color = `var(${name})`;
        document.body.appendChild(el);
        const resolved = getComputedStyle(el).color;
        el.remove();
        return resolved;
      };
      return {
        background: probe("--background"),
        surface: probe("--surface"),
        foreground: probe("--foreground"),
        muted: probe("--muted"),
        default: probe("--default"),
        accent: probe("--accent"),
        success: probe("--success"),
        danger: probe("--danger"),
        warning: probe("--warning"),
        separator: probe("--separator"),
        border: probe("--border"),
      };
    });

    expect(tokens).toEqual({
      background: "rgb(245, 245, 245)",
      surface: "rgb(255, 255, 255)",
      foreground: "rgb(24, 24, 27)",
      muted: "rgb(113, 113, 122)",
      default: "rgb(235, 235, 236)",
      accent: "rgb(4, 133, 247)",
      success: "rgb(23, 201, 100)",
      danger: "rgb(255, 56, 60)",
      warning: "rgb(245, 165, 36)",
      separator: "rgb(228, 228, 231)",
      border: "rgb(221, 222, 224)",
    });
  });
});

test.describe("unknown paths", () => {
  test("an unknown path returns 404 with the default platform document title", async ({
    page,
  }) => {
    await loginAsOwner(page);
    const response = await page.goto("/this-route-does-not-exist");
    expect(response?.status()).toBe(404);
    await expect(page).toHaveTitle("模型开放平台");
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("页面不存在");
  });
});
