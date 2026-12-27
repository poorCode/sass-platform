import { test, expect, type Page } from "@playwright/test";
import { isDesktop, loadSeed, login, oneTimeSlot } from "./helpers";

/**
 * T-PQ-09 (Key card part): `/personal` 「我的 API Key」 card — generate →
 * one-time plaintext (forced「我已保存」confirmation) → masked display; rotate
 * confirm → new plaintext → old key invalid (masked last4 changes); no-project
 * hint for an org without active projects; Viewer can own their own key; no
 * horizontal overflow at 1440×900 and 390×844. Runs serial per slot because
 * each step mutates the isolated console org fixture.
 */

/** Reads the one-time plaintext from a secret dialog and confirms it. */
async function saveOneTimeSecret(page: Page, dialogTitle: string): Promise<string> {
  const dialog = page.getByRole("dialog", { name: dialogTitle });
  await expect(dialog).toBeVisible();
  const secretValue = (await dialog.getByTestId("one-time-secret").innerText()).trim();
  expect(secretValue).toMatch(/^sk-[0-9A-Za-z]{43}$/);
  await expect(dialog.getByRole("button", { name: /复制.*明文/ })).toBeVisible();
  // Forced confirmation: the close button stays disabled until「我已保存」.
  const close = dialog.getByTestId("secret-confirm-close");
  await expect(close).toBeDisabled();
  await dialog.locator("[data-slot='checkbox-content']").click();
  await expect(close).toBeEnabled();
  await close.click();
  await expect(dialog).toBeHidden();
  return secretValue;
}

async function assertNoPageOverflow(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow, "/personal horizontal overflow").toBeLessThanOrEqual(0);
}

test.describe.serial("personal API key card", () => {
  test("owner generates a key (one-time plaintext + forced confirmation), sees masked display and rotates it", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    // Test index 6 is reserved for the /personal flows (console-actions uses
    // 1-3, console-rbac 4-5).
    const org = oneTimeSlot(seed.console_orgs, testInfo, 6);
    await login(page, org.owner);
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("个人额度");
    await assertNoPageOverflow(page);

    const card = page.getByTestId("personal-key-card");
    await expect(card).toBeVisible();
    await expect(card.getByRole("heading", { name: "我的 API Key" })).toBeVisible();

    // No key yet: generate button (not the no-project hint).
    await expect(card.getByText("还没有个人 API Key")).toBeVisible();
    await card.getByRole("button", { name: "生成我的 API Key" }).click();

    const firstSecret = await saveOneTimeSecret(page, "个人 API Key 已生成");
    const firstLast4 = firstSecret.slice(-4);

    // The card refreshes to the masked display bound to the earliest active
    // project (owner's project); no plaintext anywhere on the page.
    await expect(card.getByTestId("personal-key-masked")).toHaveText(`sk-••••••••${firstLast4}`);
    await expect(page.getByText(firstSecret)).toHaveCount(0);
    await expect(card.getByTestId("personal-key-status")).toContainText("启用中");
    await expect(card.getByTestId("personal-key-project")).toHaveText(org.project.name);
    await expect(card.getByTestId("personal-key-last-used")).toHaveText("尚未使用");
    await expect(card.getByTestId("personal-key-created")).not.toBeEmpty();
    await expect(card.getByRole("button", { name: "复制掩码" })).toBeVisible();
    await expect(card.getByRole("button", { name: "生成我的 API Key" })).toHaveCount(0);

    // Rotate: AlertDialog confirm explains the immediate invalidation; the new
    // plaintext is shown once with the forced confirmation; the masked last4
    // changes and the old key is revoked.
    const oldMasked = `sk-••••••••${firstLast4}`;
    await card.getByRole("button", { name: "重置 Key" }).click();
    const confirmDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(confirmDialog).toContainText("确认重置个人 API Key？");
    await expect(confirmDialog).toContainText("旧 Key 立刻失效");
    await confirmDialog.getByRole("button", { name: "确认重置" }).click();

    const rotatedSecret = await saveOneTimeSecret(page, "个人 API Key 已重置");
    expect(rotatedSecret).not.toBe(firstSecret);
    const newLast4 = rotatedSecret.slice(-4);
    await expect(card.getByTestId("personal-key-masked")).toHaveText(`sk-••••••••${newLast4}`);
    await expect(card.getByTestId("personal-key-masked")).not.toHaveText(oldMasked);
    await expect(card.getByTestId("personal-key-project")).toHaveText(org.project.name);
    await expect(card.getByTestId("personal-key-status")).toContainText("启用中");
  });

  test("viewer can generate and reset their own personal key without seeing the owner's", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 6);
    await login(page, org.member); // viewer role in the isolated console org
    await page.goto("/personal");

    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("个人额度");
    const card = page.getByTestId("personal-key-card");
    // Viewer's own card: no key yet (the owner's key from the previous test is
    // never visible to them).
    await expect(card.getByText("还没有个人 API Key")).toBeVisible();
    await expect(card.getByRole("button", { name: "生成我的 API Key" })).toBeVisible();

    await card.getByRole("button", { name: "生成我的 API Key" }).click();
    const secret = await saveOneTimeSecret(page, "个人 API Key 已生成");
    const last4 = secret.slice(-4);
    await expect(card.getByTestId("personal-key-masked")).toHaveText(`sk-••••••••${last4}`);
    await expect(card.getByTestId("personal-key-project")).toHaveText(org.project.name);

    // Viewer can rotate too (all active roles own their key lifecycle).
    await card.getByRole("button", { name: "重置 Key" }).click();
    const confirmDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await confirmDialog.getByRole("button", { name: "确认重置" }).click();
    const rotated = await saveOneTimeSecret(page, "个人 API Key 已重置");
    await expect(card.getByTestId("personal-key-masked")).toHaveText(
      `sk-••••••••${rotated.slice(-4)}`,
    );
    await assertNoPageOverflow(page);
  });
});

test.describe("personal API key without an active project", () => {
  test("shows the create-project hint and no generate button for an org with no projects", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    // The fresh-org owner belongs to an Organization with no projects.
    const fresh = oneTimeSlot(seed.console_orgs, testInfo, 0).fresh_owner;
    await login(page, fresh);
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    const card = page.getByTestId("personal-key-card");
    await expect(card.getByText("请先创建项目后再生成个人 API Key")).toBeVisible();
    await expect(card.getByRole("button", { name: "生成我的 API Key" })).toHaveCount(0);
    const link = card.getByRole("link", { name: "去创建项目" });
    await expect(link).toHaveAttribute("href", "/projects");
    await assertNoPageOverflow(page);

    // No extra project selector in the header on /personal.
    if (isDesktop({ viewport: page.viewportSize() })) {
      await expect(page.getByRole("banner").locator("[data-slot='select-trigger']")).toHaveCount(0);
    }
  });
});
