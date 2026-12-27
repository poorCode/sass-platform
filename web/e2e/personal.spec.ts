import { test, expect, type Page } from "@playwright/test";
import { isDesktop, loadSeed, login, oneTimeSlot, selectCapsuleOption } from "./helpers";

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

/**
 * T-PQ-09 (quota card & rules card part): `/personal` quota card (personal
 * quota tag/status chip, 已用 / 额度 pt, percentage, progress bar, period and
 * reset time, source hint) and 额度规则 card, using the isolated per-slot
 * console-org Owner whose seeded current-month personal usage is 42.5 pt of
 * the 200 pt platform default (30 pt gpt-x + 12.5 pt claude-x, 5 requests /
 * 2,300 tokens / 2 models).
 */
/** Formats a UTC timestamp in Asia/Shanghai as YYYY-MM-DD HH:mm. */
function shanghaiMinute(iso: string): string {
  const shifted = new Date(new Date(iso).getTime() + 8 * 60 * 60 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${shifted.getUTCFullYear()}-${pad(shifted.getUTCMonth() + 1)}-${pad(shifted.getUTCDate())} ${pad(shifted.getUTCHours())}:${pad(shifted.getUTCMinutes())}`;
}

test.describe.serial("personal quota card and rules card", () => {
  test("owner sees used / quota pt, progress, period, reset time, source and rules", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    // Slot index 7 is reserved for the PQ-05 quota card + /members personal
    // quota flows (indices 1-3 console-actions, 4-5 console-rbac, 6 personal key).
    const org = oneTimeSlot(seed.console_orgs, testInfo, 7);
    await login(page, org.owner);
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("个人额度");
    await assertNoPageOverflow(page);

    const card = page.getByTestId("personal-quota-card");
    await expect(card).toBeVisible();
    await expect(card.getByRole("heading", { name: "个人额度" })).toBeVisible();
    await expect(card.getByTestId("personal-quota-status")).toContainText("启用中");
    await expect(card.getByTestId("personal-quota-usage")).toHaveText("已用 42.50 pt / 200.00 pt");
    await expect(card.getByTestId("personal-quota-percent")).toContainText("已使用 21.3%");
    await expect(card.getByTestId("personal-quota-over")).toHaveCount(0);
    await expect(card.getByTestId("personal-quota-source")).toHaveText("平台默认");
    await expect(card.getByTestId("personal-quota-remaining")).toHaveText("157.50 pt");

    // Progress bar: filled ~21.25% with the accent colour while active.
    const progress = card.getByTestId("personal-quota-progress");
    await expect(progress).toHaveAttribute("aria-valuenow", "21");
    await expect(progress).toHaveAttribute("data-exhausted", "false");
    const bar = card.getByTestId("personal-quota-progress-bar");
    const geometry = await bar.evaluate((el) => {
      const track = el.parentElement!;
      const fill = el.getBoundingClientRect().width;
      const total = track.getBoundingClientRect().width;
      return { ratio: fill / total, bg: getComputedStyle(el).backgroundColor };
    });
    expect(geometry.ratio).toBeGreaterThan(0.15);
    expect(geometry.ratio).toBeLessThan(0.28);
    expect(geometry.bg).not.toBe("rgb(255, 56, 60)");

    // Period start → end and the reset time are the current UTC month in
    // Asia/Shanghai (e.g. 2026-12-01 08:00 → 2027-01-01 08:00).
    const now = new Date();
    const monthStart = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1, 0, 0, 0));
    const nextMonth = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth() + 1, 1, 0, 0, 0));
    const startText = shanghaiMinute(monthStart.toISOString());
    const endText = shanghaiMinute(nextMonth.toISOString());
    await expect(card.getByTestId("personal-quota-period")).toHaveText(`${startText} → ${endText}`);
    await expect(card.getByTestId("personal-quota-reset")).toHaveText(`${endText} 重置`);

    // Rules card: quota type, reset schedule, over-quota behaviour, billing
    // unit and non-budget models.
    const rules = page.getByTestId("personal-quota-rules-card");
    await expect(rules).toBeVisible();
    await expect(rules.getByRole("heading", { name: "额度规则" })).toBeVisible();
    await expect(rules.getByTestId("quota-rule-type")).toContainText("日历月硬控");
    await expect(rules.getByTestId("quota-rule-reset")).toContainText("每月 1 日 08:00");
    await expect(rules.getByTestId("quota-rule-overage")).toContainText("429 quota_exceeded");
    await expect(rules.getByTestId("quota-rule-billing")).toContainText("积分 pt");
    await expect(rules.getByTestId("quota-rule-non-budget")).toContainText("不占用你的额度");

    // The rest of the page still renders: Key card and no project selector.
    await expect(page.getByTestId("personal-key-card")).toBeVisible();
    if (isDesktop({ viewport: page.viewportSize() })) {
      await expect(page.getByRole("banner").locator("[data-slot='select-trigger']")).toHaveCount(0);
    }
  });

  test("viewer sees their own default quota card with zero usage", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 7);
    // Viewer: no personal usage, default 200 pt quota (read-only; the owner
    // test in this serial block never changes the viewer's quota).
    await login(page, org.member);
    await page.goto("/personal");
    const card = page.getByTestId("personal-quota-card");
    await expect(card.getByTestId("personal-quota-status")).toContainText("启用中");
    await expect(card.getByTestId("personal-quota-usage")).toHaveText("已用 0.00 pt / 200.00 pt");
    await expect(card.getByTestId("personal-quota-percent")).toContainText("已使用 0.0%");
    await expect(card.getByTestId("personal-quota-source")).toHaveText("平台默认");
    await expect(page.getByTestId("personal-quota-rules-card")).toBeVisible();
    await assertNoPageOverflow(page);
  });
});

/**
 * T-PQ-09 (members personal quota column, set-quota dialog, role visibility):
 * `/members` shows the 个人额度 column (current quota pt + source marker +
 * this month's used pt) only to Owner/Admin; the row action「设置额度」opens
 * the 「设置个人额度」dialog with pt input validation, current quota/source
 * hint, a success Toast + refresh; setting 0 pt marks the member exhausted
 * (已设置); Developer/Viewer see neither the column nor the action button.
 */
test.describe.serial("members personal quota column and set-quota dialog", () => {
  test("owner sees the personal quota column, validates the dialog input and sets a member quota", async ({
    page,
  }, testInfo) => {
    test.slow();
    const seed = loadSeed();
    // Slot index 8 is reserved for the /members personal quota flows.
    const org = oneTimeSlot(seed.console_orgs, testInfo, 8);
    await login(page, org.owner);
    await page.goto("/members");
    await assertNoPageOverflow(page);

    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable.getByRole("columnheader", { name: "个人额度" })).toBeVisible();
    await expect(membersTable.getByRole("columnheader", { name: "最后登录" })).toBeVisible();

    // Owner row: 200 pt default with 42.5 pt used this month.
    const ownerRow = membersTable.getByRole("row").filter({ hasText: org.owner.email });
    await expect(ownerRow.getByTestId(`member-personal-quota-limit-${org.owner.id}`)).toHaveText("200.00 pt");
    await expect(ownerRow.getByTestId(`member-personal-quota-source-${org.owner.id}`)).toHaveText("平台默认");
    await expect(ownerRow.getByTestId(`member-personal-quota-used-${org.owner.id}`)).toHaveText("本月已用 42.50 pt");

    // Viewer row: 200 pt default with no usage.
    const viewerRow = membersTable.getByRole("row").filter({ hasText: org.member.email });
    await expect(viewerRow.getByTestId(`member-personal-quota-limit-${org.member.id}`)).toHaveText("200.00 pt");
    await expect(viewerRow.getByTestId(`member-personal-quota-used-${org.member.id}`)).toHaveText("本月已用 0.00 pt");

    // The non-danger 设置额度 action opens the dialog with the current quota
    // prefilled, the source and the 0 / instant-effect helper text.
    await viewerRow.getByRole("button", { name: "设置额度" }).click();
    const dialog = page.getByRole("dialog", { name: "设置个人额度" });
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText("设为 0 表示禁止调用");
    await expect(dialog).toContainText("修改即时生效，降低额度不会中断进行中的请求");
    await expect(dialog.getByTestId("set-quota-current")).toContainText("200.00 pt（平台默认）");
    const input = dialog.getByLabel("月额度（pt）");
    await expect(input).toHaveValue("200.00");

    // Client validation: non-numeric and negative values show field errors.
    await input.fill("abc");
    await dialog.getByRole("button", { name: "保存额度" }).click();
    await expect(dialog).toContainText("请输入有效的数字");
    await input.fill("-5");
    await dialog.getByRole("button", { name: "保存额度" }).click();
    await expect(dialog).toContainText("月额度不能小于 0");
    await input.fill("1.1234567");
    await dialog.getByRole("button", { name: "保存额度" }).click();
    await expect(dialog).toContainText("最多支持 6 位小数");

    // Set 10.5 pt → Toast + dialog closes + row refreshes to 10.50 pt 已设置.
    await input.fill("10.5");
    await dialog.getByRole("button", { name: "保存额度" }).click();
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "个人额度已更新" }).first(),
    ).toBeVisible();
    await expect(dialog).toBeHidden();
    await expect(viewerRow.getByTestId(`member-personal-quota-limit-${org.member.id}`)).toHaveText("10.50 pt", { timeout: 10_000 });
    await expect(viewerRow.getByTestId(`member-personal-quota-source-${org.member.id}`)).toHaveText("已设置");
    await expect(viewerRow.getByTestId(`member-personal-quota-used-${org.member.id}`)).toHaveText("本月已用 0.00 pt");

    // Set the owner's quota to 0 (禁止调用): the row shows 0.00 pt 已设置 and
    // the /personal card turns 已用尽 with a danger progress bar. Wait for the
    // previous toast to dismiss first: on mobile its bottom-end placement can
    // overlap the next dialog's footer button.
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "个人额度已更新" }),
    ).toHaveCount(0, { timeout: 10_000 });
    await ownerRow.getByRole("button", { name: "设置额度" }).click();
    const ownerDialog = page.getByRole("dialog", { name: "设置个人额度" });
    await ownerDialog.getByLabel("月额度（pt）").fill("0");
    await ownerDialog.getByRole("button", { name: "保存额度" }).click();
    await expect(ownerDialog).toBeHidden();
    await expect(ownerRow.getByTestId(`member-personal-quota-limit-${org.owner.id}`)).toHaveText("0.00 pt", { timeout: 10_000 });
    await expect(ownerRow.getByTestId(`member-personal-quota-source-${org.owner.id}`)).toHaveText("已设置");

    await page.goto("/personal");
    const card = page.getByTestId("personal-quota-card");
    await expect(card.getByTestId("personal-quota-status")).toContainText("已用尽");
    await expect(card.getByTestId("personal-quota-usage")).toHaveText("已用 42.50 pt / 0.00 pt");
    await expect(card.getByTestId("personal-quota-over")).toContainText("已超支 42.50 pt");
    await expect(card.getByTestId("personal-quota-source")).toHaveText("管理员设置");
    await expect(card.getByTestId("personal-quota-progress")).toHaveAttribute("data-exhausted", "true");
    await expect(card.getByTestId("personal-quota-progress")).toHaveAttribute("aria-valuenow", "100");
    const barBg = await card.getByTestId("personal-quota-progress-bar").evaluate((el) => getComputedStyle(el).backgroundColor);
    expect(barBg).toBe("rgb(255, 56, 60)");
    await assertNoPageOverflow(page);
  });

  test("viewer does not see the personal quota column or the set-quota action", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 8);
    await login(page, org.member);
    await page.goto("/members");
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable).toContainText(org.member.email);
    await expect(membersTable.getByRole("columnheader", { name: "个人额度" })).toHaveCount(0);
    await expect(membersTable.getByRole("columnheader", { name: "最后登录" })).toHaveCount(0);
    await expect(membersTable.getByRole("button", { name: "设置额度" })).toHaveCount(0);
    await assertNoPageOverflow(page);
  });
});

/**
 * T-PQ-09 (usage & spend part): `/personal` 本月 KPI, the 用量与花费 section
 * (range presets 今天/近 7 天/近 14 天/近 30 天/自定义, 开始/结束 picker, 粒度
 * 小时/天), the two chart cards titled 今日花费（按小时）/ 今日 Tokens（按小时）
 * with their independent 总量 / 按模型 toggles (legend per model), the 按模型
 * 细分 table (dot, requests, tokens, cache hit rate, pt, share bar) and the
 * `?model=` single-model daily trend deep link with 清除模型选择. Uses the
 * isolated console-org Viewer of test index 12 whose deterministic fixture is
 * 3 requests / 3,700 tokens / 6.00 pt on gpt-x (2,500 tokens, 25.0% cache
 * hit, 3.50 pt, 58.3%) and claude-x (1,200 tokens, 20.0% cache hit, 2.50 pt,
 * 41.7%), with an owner noise row that must stay invisible.
 */
test.describe.serial("personal usage and spend", () => {
  test("viewer sees month KPIs, today hour charts with 总量/按模型 toggle, by-model table, range presets and the model trend deep link", async ({
    page,
  }, testInfo) => {
    test.slow();
    const seed = loadSeed();
    // Slot index 12 is reserved for the /personal usage & spend flows.
    const org = oneTimeSlot(seed.console_orgs, testInfo, 12);
    await login(page, org.member);
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("个人额度");
    await assertNoPageOverflow(page);

    // 本月 KPI row: 4 cards driven by the current Quota Period.
    const kpiGrid = page.getByTestId("personal-kpi-grid");
    await expect(kpiGrid).toBeVisible();
    for (const [title, value] of [
      ["本月请求", "3"],
      ["本月 Tokens", "3,700"],
      ["本月花费 pt", "6.00 pt"],
      ["覆盖模型数", "2 个"],
    ] as const) {
      const card = kpiGrid.getByRole("group", { name: title });
      await expect(card).toBeVisible();
      await expect(card).toContainText(value);
    }
    await expect(kpiGrid.getByRole("group", { name: "本月请求" })).toContainText("起累计");
    if (isDesktop({ viewport: page.viewportSize() })) {
      const cols = await kpiGrid.evaluate(
        (el) => getComputedStyle(el).gridTemplateColumns.split(" ").length,
      );
      expect(cols).toBe(4);
    } else {
      const cols = await kpiGrid.evaluate(
        (el) => getComputedStyle(el).gridTemplateColumns.split(" ").length,
      );
      expect(cols).toBe(1);
    }

    // Default view: 今天 / 按小时 — two chart cards in a 2-col (desktop) grid.
    const chartGrid = page.getByTestId("personal-chart-grid");
    await expect(chartGrid).toBeVisible();
    const chartCols = await chartGrid.evaluate(
      (el) => getComputedStyle(el).gridTemplateColumns.split(" ").length,
    );
    expect(chartCols).toBe(isDesktop({ viewport: page.viewportSize() }) ? 2 : 1);

    const ptChart = page.getByTestId("personal-pt-chart");
    const tokensChart = page.getByTestId("personal-tokens-chart");
    await expect(ptChart.getByRole("heading", { name: "今日花费（按小时）" })).toBeVisible();
    await expect(tokensChart.getByRole("heading", { name: "今日 Tokens（按小时）" })).toBeVisible();
    await expect(ptChart.getByTestId("personal-pt-chart-summary")).toContainText("本区间花费为 6.00 pt");
    await expect(tokensChart.getByTestId("personal-tokens-chart-summary")).toContainText("区间合计 3,700 tokens");
    // The default 总量 mode renders the single-series bar chart.
    await expect(ptChart.locator("[data-slot='vertical-bar-chart']")).toBeVisible();

    // Hovering a chart bar shows the tooltip with the hovered value and the
    // range total (区间合计) on both the 花费 and Tokens charts (总量 mode).
    // Scroll the bar into view first, then hover with page.mouse at its
    // viewport-relative centre (Recharts activates on the chart's tooltip
    // wrapper); touch viewports use mouse.move too (the chart has no tap
    // tooltip requirement).
    const barTooltip = page.getByRole("tooltip");
    const hoverBar = async (chart: typeof ptChart) => {
      const bar = chart.locator(".recharts-bar-rectangle").first();
      await bar.scrollIntoViewIfNeeded();
      await expect(bar).toBeVisible();
      const box = await bar.boundingBox();
      expect(box).not.toBeNull();
      await page.mouse.move(box!.x + box!.width / 2, box!.y + box!.height / 2);
      await expect(barTooltip).toBeVisible();
    };
    await hoverBar(ptChart);
    await expect(barTooltip).toContainText("区间合计：");
    await expect(barTooltip).toContainText("6.00 pt");
    await page.mouse.move(2, 2);
    await hoverBar(tokensChart);
    await expect(barTooltip).toContainText("区间合计：");
    await expect(barTooltip).toContainText("3,700 tokens");
    await page.mouse.move(2, 2);

    // 按模型 mode (multi-line) tooltip also carries the 区间合计 footer.
    await ptChart.getByRole("button", { name: "按模型" }).click();
    const surface = ptChart.locator(".recharts-surface").first();
    await surface.scrollIntoViewIfNeeded();
    const plotBox = await surface.boundingBox();
    expect(plotBox).not.toBeNull();
    await page.mouse.move(plotBox!.x + plotBox!.width / 2, plotBox!.y + plotBox!.height / 2);
    await expect(barTooltip).toBeVisible();
    await expect(barTooltip).toContainText("区间合计：");
    await expect(barTooltip).toContainText("6.00 pt");
    await page.mouse.move(2, 2);
    await ptChart.getByRole("button", { name: "总量" }).click();
    await expect(barTooltip).toBeHidden();

    // 总量 / 按模型 toggle on the 花费 chart: the legend lists both models and
    // the summary notes the per-model breakdown; the Tokens chart keeps its
    // own independent toggle.
    const ptModelToggle = ptChart.getByRole("button", { name: "按模型" });
    await expect(ptModelToggle).toHaveAttribute("aria-pressed", "false");
    await ptModelToggle.click();
    await expect(ptModelToggle).toHaveAttribute("aria-pressed", "true");
    await expect(ptChart.getByTestId("personal-pt-chart-summary")).toContainText("按模型分组明细");
    const legend = ptChart.locator("[data-slot='personal-pt-chart-legend']");
    await expect(legend).toContainText("gpt-x");
    await expect(legend).toContainText("claude-x");
    await expect(ptChart.locator("[data-slot='multi-line-chart']")).toBeVisible();
    await expect(tokensChart.getByRole("button", { name: "按模型" })).toHaveAttribute("aria-pressed", "false");
    await ptChart.getByRole("button", { name: "总量" }).click();
    await expect(ptModelToggle).toHaveAttribute("aria-pressed", "false");
    await expect(ptChart.locator("[data-slot='vertical-bar-chart']")).toBeVisible();
    await tokensChart.getByRole("button", { name: "按模型" }).click();
    await expect(tokensChart.locator("[data-slot='multi-line-chart']")).toBeVisible();
    await expect(tokensChart.locator("[data-slot='personal-tokens-chart-legend']")).toContainText("gpt-x");
    await tokensChart.getByRole("button", { name: "总量" }).click();

    // 按模型细分 table: model dot, requests, tokens, cache hit rate, pt, share.
    const table = page.getByRole("grid", { name: "按模型细分" });
    await expect(table).toBeVisible();
    for (const header of ["模型", "请求数", "TOKENS", "缓存命中", "花费 pt", "占比"]) {
      await expect(table.getByRole("columnheader", { name: header })).toBeVisible();
    }
    const gptRow = table.getByRole("row").filter({ hasText: "gpt-x" });
    await expect(gptRow).toContainText("25.0%");
    await expect(gptRow).toContainText("3.50 pt");
    await expect(gptRow).toContainText("58.3%");
    await expect(gptRow).toContainText("2,500");
    const claudeRow = table.getByRole("row").filter({ hasText: "claude-x" });
    await expect(claudeRow).toContainText("20.0%");
    await expect(claudeRow).toContainText("2.50 pt");
    await expect(claudeRow).toContainText("41.7%");
    await expect(claudeRow).toContainText("1,200");
    // The model dot is coloured (not transparent) and the share bar is filled.
    const dotColor = await table.locator("[data-testid^='personal-model-dot-']").first().evaluate(
      (el) => getComputedStyle(el).backgroundColor,
    );
    expect(dotColor).not.toBe("rgba(0, 0, 0, 0)");
    const shareWidth = await table.locator("[data-testid^='personal-model-share-']").first().evaluate(
      (el) => el.getBoundingClientRect().width,
    );
    expect(shareWidth).toBeGreaterThan(0);
    // The owner's 99 pt noise row is never visible to the viewer.
    await expect(table).not.toContainText("99");

    // Range presets: 近 7 天 switches to day buckets (?range=7d) and the chart
    // titles follow the granularity; 今天 restores the hour view.
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await expect(page).toHaveURL(/\/personal\?range=7d$/);
    await expect(page.getByTestId("personal-pt-chart").getByRole("heading", { name: "花费（按天）" })).toBeVisible();
    await expect(page.getByTestId("personal-tokens-chart").getByRole("heading", { name: "Tokens（按天）" })).toBeVisible();
    await expect(page.getByTestId("personal-pt-chart").getByTestId("personal-pt-chart-summary")).toContainText("6.00 pt");
    await assertNoPageOverflow(page);

    for (const [label, query] of [
      ["近 14 天", "range=14d"],
      ["近 30 天", "range=30d"],
    ] as const) {
      await page.getByRole("tab", { name: label }).click();
      await expect(page).toHaveURL(new RegExp(`\\?${query}$`));
      await expect(page.getByTestId("personal-pt-chart").getByRole("heading", { name: "花费（按天）" })).toBeVisible();
    }

    await page.getByRole("tab", { name: "今天" }).click();
    await expect(page).not.toHaveURL(/range=/);
    await expect(page.getByTestId("personal-pt-chart").getByRole("heading", { name: "今日花费（按小时）" })).toBeVisible();
    await expect(page.getByTestId("personal-tokens-chart").getByRole("heading", { name: "今日 Tokens（按小时）" })).toBeVisible();

    // Custom range: selecting 自定义 reveals the start/end picker with the
    // 30-day hint; the URL carries range=custom + UTC from/to.
    await page.getByRole("tab", { name: "自定义" }).click();
    await expect(page).toHaveURL(/range=custom/);
    await expect(page.getByLabel("开始时间")).toBeVisible();
    await expect(page.getByLabel("结束时间")).toBeVisible();
    await expect(page.getByText("最多可查过去 30 天。", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "应用" })).toBeVisible();

    // Granularity capsule switches hour/day explicitly; a non-default
    // granularity counts as an active filter and shows 清除筛选, which resets it.
    await page.getByRole("tab", { name: "今天" }).click();
    await expect(page.getByRole("button", { name: "清除筛选" })).toHaveCount(0);
    await selectCapsuleOption(
      page.locator("[aria-label='用量粒度']"),
      page.getByRole("menuitemradio", { name: "天" }),
    );
    await expect(page).toHaveURL(/granularity=day/);
    await expect(page.getByTestId("personal-pt-chart").getByRole("heading", { name: "今日花费（按天）" })).toBeVisible();
    const clearUsageFilters = page.getByTestId("personal-usage-section").getByRole("button", { name: "清除筛选" });
    await expect(clearUsageFilters).toBeVisible();
    await clearUsageFilters.click();
    await expect(page).not.toHaveURL(/granularity=/);
    await expect(clearUsageFilters).toHaveCount(0);
    await selectCapsuleOption(
      page.locator("[aria-label='用量粒度']"),
      page.getByRole("menuitemradio", { name: "天" }),
    );
    await expect(page).toHaveURL(/granularity=day/);
    await selectCapsuleOption(
      page.locator("[aria-label='用量粒度']"),
      page.getByRole("menuitemradio", { name: "小时" }),
    );
    await expect(page).not.toHaveURL(/granularity=/);
    await expect(clearUsageFilters).toHaveCount(0);

    // Clicking the gpt-x model row opens the ?model= single-model trend deep
    // link without silently changing the user's selected range (今天 stays 今天)
    // and defaults to day granularity for a model deep link.
    await page.getByRole("grid", { name: "按模型细分" }).getByRole("button", { name: "gpt-x" }).click();
    await expect(page).toHaveURL(/\/personal\?model=mdl_/);
    await expect(page).not.toHaveURL(/range=/);
    const trend = page.getByTestId("personal-model-trend");
    await expect(trend).toBeVisible();
    await expect(trend.getByTestId("personal-model-trend-title")).toHaveText("gpt-x 趋势（按天）");
    await expect(trend.getByTestId("personal-trend-pt-card").locator("[data-slot='vertical-bar-chart']")).toBeVisible();
    await expect(trend.getByTestId("personal-trend-tokens-card").locator("[data-slot='vertical-bar-chart']")).toBeVisible();
    // The aggregate chart grid and table are replaced by the trend sub-view.
    await expect(page.getByTestId("personal-chart-grid")).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "按模型细分" })).toHaveCount(0);
    await assertNoPageOverflow(page);

    // 清除模型选择 returns to the aggregate view for the same range (今天).
    await trend.getByRole("button", { name: "清除模型选择" }).click();
    await expect(page).toHaveURL(/\/personal$/);
    await expect(page.getByTestId("personal-model-trend")).toHaveCount(0);
    await expect(page.getByTestId("personal-chart-grid")).toBeVisible();
    await expect(page.getByRole("grid", { name: "按模型细分" })).toBeVisible();
    await assertNoPageOverflow(page);

    // The 今天 day-granularity trend's request/token totals come from the UTC
    // day bucket, which only overlaps the local「今天」window outside the
    // 00:00–08:00 Asia/Shanghai edge; widening to 近 7 天 always includes it.
    await page.getByRole("grid", { name: "按模型细分" }).getByRole("button", { name: "gpt-x" }).click();
    await expect(page).toHaveURL(/\/personal\?model=mdl_/);
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await expect(page).toHaveURL(/\/personal\?range=7d&model=mdl_/);
    await expect(trend.getByTestId("personal-model-trend-title")).toHaveText("gpt-x 趋势（按天）");
    await expect(trend.getByTestId("personal-model-trend-summary")).toContainText("共 2 次请求");
    await expect(trend.getByTestId("personal-model-trend-summary")).toContainText("2,500 tokens");
    await expect(trend.getByTestId("personal-model-trend-summary")).toContainText("3.50 pt");
    await assertNoPageOverflow(page);
  });

  test("clicking a model row cell (not the name link) also opens the trend deep link", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 12);
    await login(page, org.member);
    await page.goto("/personal");
    const table = page.getByRole("grid", { name: "按模型细分" });
    // Click a non-interactive cell of the claude-x row (the share percentage).
    await table
      .getByRole("row")
      .filter({ hasText: "claude-x" })
      .getByRole("gridcell")
      .last()
      .click();
    await expect(page).toHaveURL(/\/personal\?model=mdl_/);
    await expect(page).not.toHaveURL(/range=/);
    await expect(page.getByTestId("personal-model-trend-title")).toHaveText("claude-x 趋势（按天）");
    // Widen to 近 7 天 for the exact request/token totals (the UTC day bucket
    // does not overlap the local「今天」window during 00:00–08:00 Shanghai).
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await expect(page).toHaveURL(/\/personal\?range=7d&model=mdl_/);
    await expect(page.getByTestId("personal-model-trend-summary")).toContainText("共 1 次请求");
    await expect(page.getByTestId("personal-model-trend-summary")).toContainText("1,200 tokens");
    await expect(page.getByTestId("personal-model-trend-summary")).toContainText("2.50 pt");
    await assertNoPageOverflow(page);
  });

  test("a direct ?model= deep link shows that model's daily trend without an explicit range", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 12);
    await login(page, org.member);
    await page.goto("/personal?model=mdl_pu_gpt");
    // Unknown ids fall back to the raw filter with an empty trend rather than
    // breaking the page; find the seeded gpt-x id from the aggregate table.
    await page.goto("/personal");
    const table = page.getByRole("grid", { name: "按模型细分" });
    await expect(table).toBeVisible();
    const gptRow = table.getByRole("row").filter({ hasText: "gpt-x" });
    // A click can land before React hydrates on a busy mobile worker: retry
    // until the navigation writes the deep link.
    await expect(async () => {
      await gptRow.getByRole("button", { name: "gpt-x" }).click({ timeout: 1_000 });
      await expect(page).toHaveURL(/\/personal\?model=/, { timeout: 1_500 });
    }).toPass({ timeout: 10_000 });
    const modelId = new URL(page.url()).searchParams.get("model");
    expect(modelId).toBeTruthy();
    // Drop range= so only ?model=<id> remains: the trend still defaults to
    // day granularity and the same figures.
    await page.goto(`/personal?model=${encodeURIComponent(modelId!)}`);
    await expect(page.getByTestId("personal-model-trend")).toBeVisible();
    await expect(page.getByTestId("personal-model-trend-title")).toHaveText("gpt-x 趋势（按天）");
    // Widen to 近 7 天 for the exact request/token totals (see above).
    await page.getByRole("tab", { name: "近 7 天" }).click();
    await expect(page).toHaveURL(/\/personal\?range=7d&model=mdl_/);
    await expect(page.getByTestId("personal-model-trend-summary")).toContainText("共 2 次请求");
    await expect(page.getByTestId("personal-model-trend-summary")).toContainText("3.50 pt");
    await assertNoPageOverflow(page);
  });

  test("empty state: a fresh org owner sees zero KPIs, chart empty placeholders and an empty model table", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const fresh = oneTimeSlot(seed.console_orgs, testInfo, 12).fresh_owner;
    await login(page, fresh);
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    await assertNoPageOverflow(page);

    const kpiGrid = page.getByTestId("personal-kpi-grid");
    await expect(kpiGrid.getByRole("group", { name: "本月请求" })).toContainText("0");
    await expect(kpiGrid.getByRole("group", { name: "本月 Tokens" })).toContainText("0");
    await expect(kpiGrid.getByRole("group", { name: "本月花费 pt" })).toContainText("0.00 pt");
    await expect(kpiGrid.getByRole("group", { name: "覆盖模型数" })).toContainText("0 个");

    await expect(page.getByTestId("personal-pt-chart").getByText("所选范围内暂无用量")).toBeVisible();
    await expect(page.getByTestId("personal-tokens-chart").getByText("所选范围内暂无用量")).toBeVisible();
    await expect(page.getByRole("grid", { name: "按模型细分" })).toHaveCount(0);
    await expect(page.getByText("暂无模型用量")).toBeVisible();
    await assertNoPageOverflow(page);
  });
});
