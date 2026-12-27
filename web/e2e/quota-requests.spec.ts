import { test, expect, type Page } from "@playwright/test";
import { loadSeed, login, oneTimeSlot, selectCapsuleOption } from "./helpers";

/**
 * T-PQ-09 (quota request & approval part): `/personal` 提额申请 flow (submit →
 * pending state → cancel confirm → history; validation + counter; resubmit)
 * for a Viewer, and `/members` 提额申请 section (Owner/Admin only: approve
 * confirmation → member quota becomes the requested value immediately and the
 * personal quota column shows it; reject with an optional note; the caller's
 * own pending request has disabled approve/reject actions with a hint; status
 * filter capsule; Developer/Viewer see neither the section nor its endpoint)
 * at 1440×900 and 390×844. Runs serial per isolated console-org slot.
 */

async function assertNoPageOverflow(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - window.innerWidth,
  );
  expect(overflow, "horizontal overflow").toBeLessThanOrEqual(0);
}

/**
 * Waits until success toasts have auto-dismissed: they can overlap the mobile
 * dialog footers / row action buttons for their lifetime. HeroUI pauses a
 * toast's countdown while it is hovered or focused, so park the pointer and
 * blur first (the last click often lands where the bottom-end toast appears).
 */
async function waitForToastsGone(page: Page) {
  await page.mouse.move(1, 1);
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur?.());
  await expect(page.locator("[data-slot='toast']")).toHaveCount(0, { timeout: 15_000 });
}

test.describe.serial("personal quota request flow", () => {
  test("viewer submits a request (validation + counter), saw pending state, cancels it, and sees history", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    // Slot index 9 is reserved for the PQ-07 quota-request flows.
    const org = oneTimeSlot(seed.console_orgs, testInfo, 9);
    await login(page, org.member); // viewer in the isolated console org
    await page.goto("/personal");

    await expect(page).toHaveTitle("个人额度 · 模型开放平台");
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("个人额度");
    await assertNoPageOverflow(page);

    const card = page.getByTestId("personal-quota-request-card");
    await expect(card).toBeVisible();
    await expect(card.getByRole("heading", { name: "提额申请" })).toBeVisible();
    await expect(card.getByText("还没有提额申请")).toBeVisible();
    await expect(card.getByTestId("personal-quota-request-pending")).toHaveCount(0);

    // 申请提额 dialog: client validation for amount and reason; the reason
    // counter tracks the length; errors show no request to the server.
    await card.getByRole("button", { name: "申请提额" }).click();
    const dialog = page.getByRole("dialog", { name: "申请提额" });
    await expect(dialog).toBeVisible();
    await expect(dialog.getByTestId("quota-request-reason-count")).toHaveText("0 / 500");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toContainText("请输入期望额度");
    await expect(dialog).toContainText("请输入申请理由");

    await dialog.getByLabel("期望额度（pt）").fill("abc");
    await dialog.getByLabel("理由").fill("需要更多额度");
    await expect(dialog.getByTestId("quota-request-reason-count")).toHaveText("6 / 500");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toContainText("请输入有效的数字");

    await dialog.getByLabel("期望额度（pt）").fill("0");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toContainText("期望额度必须大于 0");
    await dialog.getByLabel("期望额度（pt）").fill("1.1234567");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toContainText("最多支持 6 位小数");

    // Valid submission: 300 pt + reason → Toast → dialog closes → pending
    // state replaces the 申请提额 button and the history lists 待审批.
    await dialog.getByLabel("期望额度（pt）").fill("300");
    await dialog.getByLabel("理由").fill("批量任务需要更多预算");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "提额申请已提交" }).first(),
    ).toBeVisible();
    await expect(dialog).toBeHidden();
    await expect(card.getByRole("button", { name: "申请提额" })).toHaveCount(0);
    const pending = card.getByTestId("personal-quota-request-pending");
    await expect(pending).toContainText("期望额度 300.00 pt", { timeout: 10_000 });
    await expect(pending).toContainText("等待组织 Owner/Admin 审批");
    await expect(pending).toContainText("批量任务需要更多预算");
    await expect(card.getByTestId("personal-quota-request-pending-status")).toContainText("待审批");
    const history = card.getByTestId("personal-quota-request-history");
    await expect(history).toContainText("期望额度 300.00 pt");
    await expect(history).toContainText("待审批");
    await expect(history).toContainText("理由：批量任务需要更多预算");
    await assertNoPageOverflow(page);

    // Cancel: AlertDialog confirm → Toast → pending cleared, 申请提额 returns,
    // history keeps the cancelled row.
    await waitForToastsGone(page);
    await pending.getByRole("button", { name: "取消申请" }).click();
    const confirm = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(confirm).toContainText("确认取消提额申请？");
    await expect(confirm).toContainText("300.00 pt");
    await confirm.getByRole("button", { name: "确认取消申请" }).click();
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "提额申请已取消" }).first(),
    ).toBeVisible();
    await expect(card.getByTestId("personal-quota-request-pending")).toHaveCount(0, { timeout: 10_000 });
    await expect(card.getByRole("button", { name: "申请提额" })).toBeVisible();
    await expect(history).toContainText("已取消");
    await expect(history).toContainText("期望额度 300.00 pt");

    // A cancelled request allows submitting again; the new pending request
    // shows in the history above the cancelled one.
    await waitForToastsGone(page);
    await card.getByRole("button", { name: "申请提额" }).click();
    const dialog2 = page.getByRole("dialog", { name: "申请提额" });
    await dialog2.getByLabel("期望额度（pt）").fill("350.5");
    await dialog2.getByLabel("理由").fill("再申请一次");
    await dialog2.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog2).toBeHidden();
    await expect(card.getByTestId("personal-quota-request-pending")).toContainText("期望额度 350.50 pt", {
      timeout: 10_000,
    });
    await expect(history).toContainText("待审批");
    await expect(history).toContainText("已取消");
    await assertNoPageOverflow(page);
  });
});

test.describe.serial("members quota request review", () => {
  test("owner approves a viewer's request (instant quota), rejects another with a note, and cannot act on their own", async ({
    page,
  }, testInfo) => {
    test.slow();
    const seed = loadSeed();
    // Slot index 10: the viewer's pending request here must never collide with
    // the personal flow (which owns slot index 9).
    const org = oneTimeSlot(seed.console_orgs, testInfo, 10);

    // Step 1: as the Viewer, submit a pending request (will be approved).
    await login(page, org.member);
    await page.goto("/personal");
    const card = page.getByTestId("personal-quota-request-card");
    await card.getByRole("button", { name: "申请提额" }).click();
    let dialog = page.getByRole("dialog", { name: "申请提额" });
    await dialog.getByLabel("期望额度（pt）").fill("320");
    await dialog.getByLabel("理由").fill("批量任务需要更多预算");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toBeHidden();
    await expect(card.getByTestId("personal-quota-request-pending")).toContainText("320.00 pt", {
      timeout: 10_000,
    });

    // Step 2: as the Owner, submit their own request too (to check the own
    // request has disabled actions + hint).
    await page.context().clearCookies();
    await login(page, org.owner);
    await page.goto("/personal");
    const ownerCard = page.getByTestId("personal-quota-request-card");
    await ownerCard.getByRole("button", { name: "申请提额" }).click();
    dialog = page.getByRole("dialog", { name: "申请提额" });
    await dialog.getByLabel("期望额度（pt）").fill("500");
    await dialog.getByLabel("理由").fill("所有者自己的申请");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toBeHidden();
    await expect(ownerCard.getByTestId("personal-quota-request-pending")).toContainText("500.00 pt", {
      timeout: 10_000,
    });

    // Step 3: /members 提额申请 section (default pending filter).
    await page.goto("/members");
    await expect(page).toHaveTitle("成员与组织 · 模型开放平台");
    await assertNoPageOverflow(page);
    const section = page.getByTestId("quota-requests-heading");
    await expect(section).toHaveText("提额申请（2）");
    const requestsTable = page.getByRole("grid", { name: "提额申请列表" });
    await expect(requestsTable.getByRole("columnheader", { name: "申请人" })).toBeVisible();
    await expect(requestsTable.getByRole("columnheader", { name: "期望额度" })).toBeVisible();
    await expect(requestsTable.getByRole("columnheader", { name: "理由" })).toBeVisible();

    // Viewer's request: actionable approve/reject; the members table's 个人额度
    // cell hints 「申请升至 320.00 pt」.
    const viewerRow = requestsTable.getByRole("row").filter({ hasText: org.member.email });
    await expect(viewerRow).toContainText("320.00 pt");
    await expect(viewerRow).toContainText("批量任务需要更多预算");
    await expect(viewerRow).toContainText("待审批");
    await expect(viewerRow.getByRole("button", { name: "批准" })).toBeEnabled();
    await expect(viewerRow.getByRole("button", { name: "拒绝" })).toBeEnabled();
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    const viewerMemberRow = membersTable.getByRole("row").filter({ hasText: org.member.email });
    await expect(viewerMemberRow.getByTestId(`member-pending-quota-request-${org.member.id}`)).toHaveText(
      "申请升至 320.00 pt",
    );

    // Owner's own request: both actions disabled with the self-approval hint.
    const ownerRow = requestsTable.getByRole("row").filter({ hasText: org.owner.email });
    await expect(ownerRow.getByRole("button", { name: "批准" })).toBeDisabled();
    await expect(ownerRow.getByRole("button", { name: "拒绝" })).toBeDisabled();
    await expect(ownerRow.getByTestId(/quota-request-self-hint-/)).toHaveText("不能审批自己的申请");

    // Approve the viewer's request: AlertDialog confirm explains the instant
    // quota change → Toast → row leaves the pending list; the members table
    // shows the new 320.00 pt 已设置 and the pending hint is gone.
    await viewerRow.getByRole("button", { name: "批准" }).click();
    const approveDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(approveDialog).toContainText(`批准 ${org.member.email} 的提额申请？`);
    await expect(approveDialog).toContainText("将该成员的个人额度设为 320.00 pt，即时生效");
    await approveDialog.getByRole("button", { name: "确认批准" }).click();
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "提额申请已批准" }).first(),
    ).toBeVisible();
    await expect(approveDialog).toBeHidden();
    await expect(section).toHaveText("提额申请（1）", { timeout: 10_000 });
    await expect(requestsTable.getByRole("row").filter({ hasText: org.member.email })).toHaveCount(0);
    await expect(
      viewerMemberRow.getByTestId(`member-personal-quota-limit-${org.member.id}`),
    ).toHaveText("320.00 pt", { timeout: 10_000 });
    await expect(
      viewerMemberRow.getByTestId(`member-personal-quota-source-${org.member.id}`),
    ).toHaveText("已设置");
    await expect(viewerMemberRow.getByTestId(`member-pending-quota-request-${org.member.id}`)).toHaveCount(0);

    // Status filter capsule: 已批准 shows the approved request with its decided
    // time; 全部 shows both approved + pending (owner's own).
    await waitForToastsGone(page);
    await selectCapsuleOption(
      page.locator("[aria-label='提额申请状态筛选']"),
      page.getByRole("menuitemradio", { name: "已批准" }),
    );
    await expect(page).toHaveURL(/rq_status=approved/);
    const approvedRow = requestsTable.getByRole("row").filter({ hasText: org.member.email });
    await expect(approvedRow).toContainText("已批准");
    await expect(approvedRow.getByRole("button", { name: "批准" })).toBeDisabled();
    await selectCapsuleOption(
      page.locator("[aria-label='提额申请状态筛选']"),
      page.getByRole("menuitemradio", { name: "全部" }),
    );
    await expect(page).toHaveURL(/rq_status=all/);
    await expect(page.getByTestId("quota-requests-heading")).toHaveText("提额申请（2）");
    await expect(requestsTable).toContainText(org.member.email);
    await expect(requestsTable).toContainText(org.owner.email);
    // A non-default status filter counts as active: 清除筛选 resets it to the
    // default pending filter and disappears.
    const clearRequestFilters = page
      .getByRole("search", { name: "筛选提额申请" })
      .getByRole("button", { name: "清除筛选" });
    await expect(clearRequestFilters).toBeVisible();
    await clearRequestFilters.click();
    await expect(page).not.toHaveURL(/rq_status=/);
    await expect(clearRequestFilters).toHaveCount(0);
    await expect(page.getByTestId("quota-requests-heading")).toHaveText("提额申请（1）");

    // Step 4: as the Viewer again, submit a second request (will be rejected).
    await page.context().clearCookies();
    await login(page, org.member);
    await page.goto("/personal");
    // The viewer's card now shows the approved request's 320 pt quota and the
    // approved row in history.
    const quotaCard = page.getByTestId("personal-quota-card");
    await expect(quotaCard.getByTestId("personal-quota-usage")).toHaveText("已用 0.00 pt / 320.00 pt");
    await expect(quotaCard.getByTestId("personal-quota-source")).toHaveText("管理员设置");
    await expect(page.getByTestId("personal-quota-request-history")).toContainText("已批准");
    await page.getByTestId("personal-quota-request-card").getByRole("button", { name: "申请提额" }).click();
    dialog = page.getByRole("dialog", { name: "申请提额" });
    await dialog.getByLabel("期望额度（pt）").fill("450");
    await dialog.getByLabel("理由").fill("还想再多一点");
    await dialog.getByRole("button", { name: "提交申请" }).click();
    await expect(dialog).toBeHidden();
    await expect(page.getByTestId("personal-quota-request-pending")).toContainText("450.00 pt", {
      timeout: 10_000,
    });

    // Step 5: as the Owner, reject it with a note (≤ 500 chars counter).
    await page.context().clearCookies();
    await login(page, org.owner);
    await page.goto("/members");
    const pendingViewerRow = page
      .getByRole("grid", { name: "提额申请列表" })
      .getByRole("row")
      .filter({ hasText: org.member.email });
    await pendingViewerRow.getByRole("button", { name: "拒绝" }).click();
    const rejectDialog = page.getByRole("dialog", { name: "拒绝提额申请" });
    await expect(rejectDialog).toContainText(`拒绝 ${org.member.email} 期望额度 450.00 pt 的申请`);
    await expect(rejectDialog.getByTestId("reject-note-count")).toHaveText("0 / 500");
    await rejectDialog.getByLabel("备注（可选）").fill("请先使用不扣预算模型");
    await expect(rejectDialog.getByTestId("reject-note-count")).toHaveText("10 / 500");
    await rejectDialog.getByRole("button", { name: "确认拒绝" }).click();
    await expect(
      page.locator("[data-slot='toast'] [data-slot='toast-title']", { hasText: "提额申请已拒绝" }).first(),
    ).toBeVisible();
    await expect(rejectDialog).toBeHidden();
    await expect(
      page.getByRole("grid", { name: "提额申请列表" }).getByRole("row").filter({ hasText: org.member.email }),
    ).toHaveCount(0, { timeout: 10_000 });
    // Reject keeps the member's quota at the approved 320 pt.
    await expect(
      viewerMemberRow.getByTestId(`member-personal-quota-limit-${org.member.id}`),
    ).toHaveText("320.00 pt");
    await expect(viewerMemberRow.getByTestId(`member-pending-quota-request-${org.member.id}`)).toHaveCount(0);

    // Step 6: the rejected request is visible in the 已拒绝 filter and in the
    // viewer's own history with the decision note.
    await waitForToastsGone(page);
    await selectCapsuleOption(
      page.locator("[aria-label='提额申请状态筛选']"),
      page.getByRole("menuitemradio", { name: "已拒绝" }),
    );
    const rejectedRow = page
      .getByRole("grid", { name: "提额申请列表" })
      .getByRole("row")
      .filter({ hasText: org.member.email });
    await expect(rejectedRow).toContainText("已拒绝");
    await expect(rejectedRow).toContainText("审批备注：请先使用不扣预算模型");
    await expect(rejectedRow.getByRole("button", { name: "拒绝" })).toBeDisabled();

    await page.context().clearCookies();
    await login(page, org.member);
    await page.goto("/personal");
    const history = page.getByTestId("personal-quota-request-history");
    await expect(history).toContainText("已拒绝");
    await expect(history).toContainText("审批备注：请先使用不扣预算模型");
    await expect(history).toContainText("已批准");
    await expect(page.getByTestId("personal-quota-card").getByTestId("personal-quota-usage")).toHaveText(
      "已用 0.00 pt / 320.00 pt",
    );
    await assertNoPageOverflow(page);
  });

  test("viewer does not see the members quota-request section or the personal quota column", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    // Slot index 11 is reserved for the /members quota-request role visibility checks.
    const org = oneTimeSlot(seed.console_orgs, testInfo, 11);
    await login(page, org.member); // viewer
    await page.goto("/members");
    await expect(page.getByRole("grid", { name: "成员列表" })).toContainText(org.member.email);
    await expect(page.getByTestId("quota-requests-heading")).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "提额申请列表" })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "提额申请状态筛选" })).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "成员列表" }).getByRole("columnheader", { name: "个人额度" })).toHaveCount(0);
    await assertNoPageOverflow(page);
  });

  test("developer sees neither section nor actions on /members and stays Chinese-only", async ({
    page,
  }) => {
    // The isolated console orgs have an Owner + Viewer only; the shared
    // main-org Developer is used for this read-only visibility check.
    const seed = loadSeed();
    await login(page, seed.developer);
    // The main org has more than 20 members (the developer sorts onto page 2);
    // narrow to the developer's own row with the server-side email search.
    await page.goto(`/members?mq=${encodeURIComponent(seed.developer.email)}`);
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable).toContainText(seed.developer.email);
    await expect(page.getByTestId("quota-requests-heading")).toHaveCount(0);
    await expect(page.getByRole("grid", { name: "提额申请列表" })).toHaveCount(0);
    await expect(membersTable.getByRole("columnheader", { name: "个人额度" })).toHaveCount(0);
    await expect(page.locator("html")).toHaveAttribute("lang", "zh-CN");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
    await assertNoPageOverflow(page);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("成员与组织");
  });
});
