import { test, expect } from "@playwright/test";
import { loginAsOwner } from "./helpers";

/**
 * Frontend error reporting (docs/operations/observability.md §6): uncaught
 * errors and unhandled rejections are deduped and POSTed to
 * `/console/api/client-errors` with the whitelisted payload; reporting
 * failures stay silent and never break the page.
 */
test.describe("client error reporting", () => {
  test("reports an uncaught error once with the whitelisted payload", async ({ page }) => {
    await loginAsOwner(page);
    await page.goto("/docs");

    const requests: { postData: string | null }[] = [];
    page.on("request", (req) => {
      if (req.url().endsWith("/console/api/client-errors")) {
        requests.push({ postData: req.postData() });
      }
    });

    // Throw the same uncaught error twice: the deduper reports it once.
    await page.evaluate(() => {
      const throwOnce = () => {
        setTimeout(() => {
          throw new Error("e2e-uncaught-boom");
        }, 0);
      };
      throwOnce();
      window.setTimeout(throwOnce, 30);
    });
    await expect.poll(() => requests.length, { timeout: 5000 }).toBe(1);

    const payload = JSON.parse(requests[0].postData ?? "{}");
    expect(payload.route).toBe("/docs");
    expect(payload.message).toContain("e2e-uncaught-boom");
    expect(typeof payload.user_agent).toBe("string");
    expect(payload.user_agent.length).toBeGreaterThan(0);
    // Only whitelisted keys are sent.
    expect(Object.keys(payload).sort()).toEqual(
      ["message", "route", "stack", "user_agent"].filter((k) => k in payload).sort(),
    );
  });

  test("reports an unhandled promise rejection and stays silent on failure", async ({
    page,
  }) => {
    await loginAsOwner(page);
    await page.goto("/docs");

    const requests: string[] = [];
    page.on("request", (req) => {
      if (req.url().endsWith("/console/api/client-errors")) {
        requests.push(req.postData() ?? "");
      }
    });
    // Make the reporting endpoint fail: the page must stay usable.
    await page.route("**/console/api/client-errors", (route) => route.abort());

    await page.evaluate(() => {
      void Promise.reject(new Error("e2e-unhandled-rejection"));
    });
    await expect.poll(() => requests.length, { timeout: 5000 }).toBe(1);
    expect(JSON.parse(requests[0]).message).toContain("e2e-unhandled-rejection");

    // The page is unaffected by the silent reporting failure.
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText(
      "接入文档与错误码",
    );
  });
});
