import { test, expect } from "@playwright/test";
import { loadSeed, login, oneTimeSlot, selectCapsuleOption, selectOption } from "./helpers";

/**
 * T-WEB-04 (write interactions): isolated per-(viewport, retry) console
 * Organizations keep these flows away from the shared tenant Org:
 * - /keys: create → one-time plaintext modal + copy + forced「我已保存」,
 *   rename, disable/enable, rotate (new plaintext), revoke confirm;
 * - /projects: create, rename, archive/restore, delete with the current
 *   password;
 * - /members: create invitation → one-time link/token (no email), resend,
 *   revoke, org rename, switch org, role change, remove member with password,
 *   leave org.
 * Runs serial because each step mutates the fixture organisation.
 */
test.describe.serial("console key management", () => {
  test("creates a key (one-time secret + forced confirmation), renames, disables/enables, rotates and revokes", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 1);
    await login(page, org.owner);
    await page.goto(`/keys?project=${org.project.id}`);

    const table = page.getByRole("grid", { name: "API Key 列表" });
    await expect(table).toContainText(org.api_key.name);
    await expect(table).toContainText("启用中");

    // Create → one-time plaintext modal; closing is blocked until「我已保存」.
    await page.getByRole("button", { name: "创建 API Key" }).first().click();
    const createDialog = page.getByRole("dialog", { name: "创建 API Key" });
    await expect(createDialog).toBeVisible();
    await createDialog.getByRole("button", { name: "创建", exact: true }).click();
    await expect(createDialog).toContainText("请输入 Key 名称");

    await createDialog.getByLabel("名称").fill("E2E 新 Key");
    await createDialog.getByRole("button", { name: "创建", exact: true }).click();

    const secretDialog = page.getByRole("dialog", { name: "API Key 已创建" });
    await expect(secretDialog).toBeVisible();
    const secret = secretDialog.getByTestId("one-time-secret");
    const secretValue = (await secret.innerText()).trim();
    expect(secretValue).toMatch(/^sk-/);
    await expect(secretDialog.getByRole("button", { name: "复制API Key 明文" })).toBeVisible();
    // Forced confirmation: the close button stays disabled until「我已保存」.
    const close = secretDialog.getByTestId("secret-confirm-close");
    await expect(close).toBeDisabled();
    await secretDialog.locator("[data-slot='checkbox-content']").click();
    await expect(close).toBeEnabled();
    await close.click();
    await expect(secretDialog).toBeHidden();

    // The new key appears in the table (server refreshed); the secret is gone.
    await expect(table).toContainText("E2E 新 Key");

    // Rename it.
    const row = table.getByRole("row").filter({ hasText: "E2E 新 Key" });
    await row.getByRole("button", { name: "重命名" }).click();
    const renameDialog = page.getByRole("dialog", { name: "重命名 API Key" });
    const nameInput = renameDialog.getByLabel("Key 名称");
    await nameInput.fill("E2E 改名 Key");
    await renameDialog.getByRole("button", { name: "保存" }).click();
    await expect(renameDialog).toBeHidden();
    await expect(table).toContainText("E2E 改名 Key");

    // Disable → status chip 已禁用, button becomes 启用; then enable again.
    const renamedRow = table.getByRole("row").filter({ hasText: "E2E 改名 Key" });
    await renamedRow.getByRole("button", { name: "禁用" }).click();
    await expect(renamedRow).toContainText("已禁用");
    await renamedRow.getByRole("button", { name: "启用" }).click();
    await expect(renamedRow).toContainText("启用中");

    // Rotate: confirm dialog explains no grace period; a new plaintext appears.
    await renamedRow.getByRole("button", { name: "轮换" }).click();
    const rotateDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(rotateDialog).toContainText("确认轮换 API Key「E2E 改名 Key」？");
    await expect(rotateDialog).toContainText("无宽限期");
    await rotateDialog.getByRole("button", { name: "确认轮换" }).click();
    const rotatedDialog = page.getByRole("dialog", { name: "API Key 已轮换" });
    await expect(rotatedDialog).toBeVisible();
    const rotatedSecret = (await rotatedDialog.getByTestId("one-time-secret").innerText()).trim();
    expect(rotatedSecret).toMatch(/^sk-/);
    expect(rotatedSecret).not.toBe(secretValue);
    await rotatedDialog.locator("[data-slot='checkbox-content']").click();
    await rotatedDialog.getByTestId("secret-confirm-close").click();
    await expect(rotatedDialog).toBeHidden();

    // After rotate there are two rows with the same name: the old revoked key
    // and the new active replacement. Revoke the active one (AlertDialog confirms
    // the irreversible revoke); it gets no write buttons afterwards.
    const rowsByName = table.getByRole("row").filter({ hasText: "E2E 改名 Key" });
    await expect(rowsByName).toHaveCount(2, { timeout: 10_000 });
    const oldRow = rowsByName.filter({ hasText: "已吊销" });
    await expect(oldRow).toHaveCount(1);
    await expect(oldRow.getByRole("button", { name: "轮换" })).toHaveCount(0);
    const activeRow = rowsByName.filter({ hasText: "启用中" });
    // Row action icon buttons carry a tooltip with the action name.
    await activeRow.getByRole("button", { name: "事件" }).hover();
    await expect(page.getByRole("tooltip")).toContainText("事件");
    await activeRow.getByRole("button", { name: "吊销" }).click();
    const revokeDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(revokeDialog).toContainText("不可恢复");
    await revokeDialog.getByRole("button", { name: "确认吊销" }).click();
    await expect(revokeDialog).toBeHidden();
    await expect(rowsByName.filter({ hasText: "已吊销" })).toHaveCount(2, { timeout: 10_000 });

    // Status filter capsule narrows the table to revoked keys.
    await selectCapsuleOption(
      page.locator("[aria-label='状态筛选']"),
      page.getByRole("menuitemradio", { name: "已吊销" }),
    );
    await expect(page).toHaveURL(/status=revoked/);
    await expect(table.getByRole("row").filter({ hasText: "E2E 改名 Key" })).toHaveCount(2);
    await expect(table).not.toContainText(org.api_key.name);

    // Owner/Admin see the key's audit trail (events dialog).
    await page.getByRole("button", { name: "清除筛选" }).click();
    await expect(page).not.toHaveURL(/status=revoked/);
    await expect(table.getByRole("row").filter({ hasText: "E2E 改名 Key" })).toHaveCount(2);
    // Both rows sharing the name are revoked now; either carries audit events.
    const eventRow = table.getByRole("row").filter({ hasText: "E2E 改名 Key" }).first();
    await eventRow.getByRole("button", { name: "事件" }).click();
    const eventsDialog = page.getByRole("dialog", { name: /审计事件 · E2E 改名 Key/ });
    await expect(eventsDialog).toBeVisible();
    await expect(eventsDialog).toContainText("api_key.", { timeout: 10_000 });
    await eventsDialog.getByRole("button", { name: "关闭" }).first().click();
    await expect(eventsDialog).toBeHidden();
  });
});

test.describe.serial("console projects", () => {
  test("creates, renames, archives, restores and deletes a project (delete requires the current password)", async ({
    page,
  }, testInfo) => {
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 2);
    await login(page, org.owner);
    await page.goto("/projects");
    await expect(page).toHaveTitle("项目 · 模型开放平台");

    const table = page.getByRole("grid", { name: "项目列表" });
    await expect(table).toContainText(org.project.name);

    // Search capsule filters server-side via ?q= after the 300ms debounce;
    // clearing restores the full list.
    await page.getByRole("searchbox", { name: "搜索项目名称" }).fill("空项目");
    await expect(page).toHaveURL(/\/projects\?q=/);
    await expect(table).toContainText(org.empty_project.name);
    await expect(table).not.toContainText(org.project.name);
    await page.getByRole("search", { name: "搜索项目" }).getByRole("button", { name: "清除筛选" }).click();
    await expect(page).not.toHaveURL(/q=/);
    await expect(table).toContainText(org.project.name);

    // Create.
    await page.getByRole("button", { name: "新建项目" }).click();
    const createDialog = page.getByRole("dialog", { name: "新建项目" });
    await createDialog.getByRole("button", { name: "创建", exact: true }).click();
    await expect(createDialog).toContainText("请输入项目名称");
    await createDialog.getByLabel("项目名称").fill("E2E 临时项目");
    await createDialog.getByRole("button", { name: "创建", exact: true }).click();
    await expect(createDialog).toBeHidden();
    await expect(table).toContainText("E2E 临时项目");

    // Rename.
    const row = table.getByRole("row").filter({ hasText: "E2E 临时项目" });
    await row.getByRole("button", { name: "改名" }).click();
    const renameDialog = page.getByRole("dialog", { name: "项目改名" });
    await renameDialog.getByLabel("项目名称").fill("E2E 改名项目");
    await renameDialog.getByRole("button", { name: "保存" }).click();
    await expect(renameDialog).toBeHidden();
    await expect(table).toContainText("E2E 改名项目");

    // Archive (confirm) → 已归档 badge + 已归档 · 只读; delete is hidden.
    const renamedRow = table.getByRole("row").filter({ hasText: "E2E 改名项目" });
    await renamedRow.getByRole("button", { name: "归档" }).click();
    const archiveDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(archiveDialog).toContainText("确认归档项目「E2E 改名项目」？");
    await archiveDialog.getByRole("button", { name: "确认归档" }).click();
    await expect(archiveDialog).toBeHidden();
    const archivedRow = table.getByRole("row").filter({ hasText: "E2E 改名项目" });
    await expect(archivedRow).toContainText("已归档");
    await expect(archivedRow.getByTestId("archived-readonly-badge")).toHaveText("已归档 · 只读");
    await expect(archivedRow.getByRole("button", { name: "删除" })).toHaveCount(0);

    // Restore.
    await archivedRow.getByRole("button", { name: "恢复" }).click();
    const restoreDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(restoreDialog).toContainText("确认恢复项目「E2E 改名项目」？");
    await restoreDialog.getByRole("button", { name: "确认恢复" }).click();
    await expect(restoreDialog).toBeHidden();
    const activeRow = table.getByRole("row").filter({ hasText: "E2E 改名项目" });
    await expect(activeRow).not.toContainText("已归档 · 只读");

    // Delete: wrong password → inline error with request_id; correct → removed.
    await activeRow.getByRole("button", { name: "删除" }).click();
    const deleteDialog = page.getByRole("dialog", { name: "删除项目「E2E 改名项目」" });
    await deleteDialog.getByLabel("当前密码").fill("wrong-password-123");
    await deleteDialog.getByRole("button", { name: "确认删除" }).click();
    await expect(deleteDialog).toContainText("邮箱或密码错误");
    await deleteDialog.getByLabel("当前密码").fill(org.owner.password);
    await deleteDialog.getByRole("button", { name: "确认删除" }).click();
    await expect(deleteDialog).toBeHidden();
    await expect(table).not.toContainText("E2E 改名项目");
  });
});

test.describe.serial("console members and organization", () => {
  test("renames the org, changes a role, removes a member with password, invites/resends/revokes and leaves", async ({
    page,
  }, testInfo) => {
    // Long serial flow (org rename, two searches, role change, invite /
    // resend / revoke, password dialogs, leave); the mobile project runs it
    // close to the default 30s budget.
    test.slow();
    const seed = loadSeed();
    const org = oneTimeSlot(seed.console_orgs, testInfo, 3);
    await login(page, org.owner);
    await page.goto("/members");
    await expect(page).toHaveTitle("成员与组织 · 模型开放平台");

    // Organization rename.
    const orgCard = page.getByRole("group", { name: "组织" });
    const orgName = orgCard.getByLabel("组织名称");
    await expect(orgName).toHaveValue(org.name);
    await orgName.fill(`${org.name} 改名`);
    await orgCard.getByRole("button", { name: "保存名称" }).click();
    await expect(orgCard.getByLabel("组织名称")).toHaveValue(`${org.name} 改名`);

    // Members table: owner sees last_login_at; the viewer member is removable.
    const membersTable = page.getByRole("grid", { name: "成员列表" });
    await expect(membersTable).toContainText(org.owner.email);
    await expect(membersTable).toContainText(org.member.email);
    await expect(membersTable.getByRole("columnheader", { name: "最后登录" })).toBeVisible();

    // Member search capsule filters server-side by email (?mq=); clearing restores.
    await page.getByRole("searchbox", { name: "搜索成员邮箱" }).fill("console-member");
    await expect(page).toHaveURL(/mq=console-member/);
    await expect(membersTable).toContainText(org.member.email);
    await expect(membersTable).not.toContainText(org.owner.email);
    await page.getByRole("search", { name: "搜索成员" }).getByRole("button", { name: "清除筛选" }).click();
    await expect(page).not.toHaveURL(/mq=/);
    await expect(membersTable).toContainText(org.owner.email);

    // Change the viewer → developer (non-owner role change needs no password).
    const memberRow = membersTable.getByRole("row").filter({ hasText: org.member.email });
    await selectOption(
      memberRow.locator("[data-slot='select-trigger']"),
      page.getByRole("option", { name: "开发者" }),
    );
    await expect(membersTable.getByRole("row").filter({ hasText: org.member.email })).toContainText("开发者");

    // Invite: email + role → one-time invite link + token (no email sent).
    await page.getByRole("button", { name: "邀请成员" }).first().click();
    const inviteDialog = page.getByRole("dialog", { name: "邀请成员" });
    await inviteDialog.getByLabel("邮箱").fill("not-an-email");
    await inviteDialog.getByRole("button", { name: "创建邀请" }).click();
    await expect(inviteDialog).toContainText("请输入有效的邮箱地址");
    await inviteDialog.getByLabel("邮箱").fill("invitee-e2e@example.com");
    await inviteDialog.getByRole("button", { name: "创建邀请" }).click();

    const secretDialog = page.getByRole("dialog", { name: "邀请已创建" });
    await expect(secretDialog).toBeVisible();
    await expect(secretDialog).toContainText("平台不会发送邮件");
    const link = (await secretDialog.getByTestId("one-time-secret").innerText()).trim();
    expect(link).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/invite\/[A-Za-z0-9_-]{20,}$/);
    const token = (await secretDialog.getByTestId("one-time-extra").innerText()).trim();
    expect(token).toMatch(/^[A-Za-z0-9_-]{20,}$/);
    await secretDialog.locator("[data-slot='checkbox-content']").click();
    await secretDialog.getByTestId("secret-confirm-close").click();
    await expect(secretDialog).toBeHidden();

    // Invitation search capsule filters server-side by email (?iq=): a
    // non-matching keyword shows the filtered empty state; clearing restores.
    const inviteSearch = page.getByRole("searchbox", { name: "搜索邀请邮箱" });
    await inviteSearch.fill("no-such-invitee");
    await expect(page).toHaveURL(/iq=no-such-invitee/);
    await expect(page.getByText("没有符合条件的邀请")).toBeVisible();
    await page.getByRole("search", { name: "搜索邀请" }).getByRole("button", { name: "清除筛选" }).click();
    await expect(page).not.toHaveURL(/iq=/);

    // Invitations table shows it pending; resend produces a fresh one-time link.
    const invitesTable = page.getByRole("grid", { name: "邀请列表" });
    const inviteRow = invitesTable.getByRole("row").filter({ hasText: "invitee-e2e@example.com" });
    await expect(inviteRow).toContainText("待接受");
    await inviteRow.getByRole("button", { name: "重发" }).click();
    const resendDialog = page.getByRole("dialog", { name: "邀请已重新发送" });
    await expect(resendDialog).toBeVisible();
    const newToken = (await resendDialog.getByTestId("one-time-extra").innerText()).trim();
    expect(newToken).not.toBe(token);
    await resendDialog.locator("[data-slot='checkbox-content']").click();
    await resendDialog.getByTestId("secret-confirm-close").click();

    // Revoke with confirmation.
    const afterResendRow = invitesTable.getByRole("row").filter({ hasText: "invitee-e2e@example.com" });
    await afterResendRow.getByRole("button", { name: "撤销" }).click();
    const revokeDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await expect(revokeDialog).toContainText("确认撤销对 invitee-e2e@example.com 的邀请？");
    await revokeDialog.getByRole("button", { name: "确认撤销" }).click();
    await expect(invitesTable.getByRole("row").filter({ hasText: "invitee-e2e@example.com" })).toContainText("已撤销");

    // Remove member requires the current password (wrong → error; right → gone).
    const rowToRemove = membersTable.getByRole("row").filter({ hasText: org.member.email });
    await rowToRemove.getByRole("button", { name: "移除" }).click();
    const removeDialog = page.getByRole("dialog", { name: `移除成员 ${org.member.email}？` });
    await removeDialog.getByLabel("当前密码").fill("wrong-password-123");
    await removeDialog.getByRole("button", { name: "确认移除" }).click();
    await expect(removeDialog).toContainText("邮箱或密码错误");
    await removeDialog.getByLabel("当前密码").fill(org.owner.password);
    await removeDialog.getByRole("button", { name: "确认移除" }).click();
    await expect(removeDialog).toBeHidden();
    await expect(membersTable).not.toContainText(org.member.email);

    // Leave org: the sole Owner is rejected (409 last_owner) with a request_id.
    await page.getByRole("button", { name: "退出组织" }).click();
    const leaveDialog = page.locator("[data-slot='alert-dialog-dialog']");
    await leaveDialog.getByRole("button", { name: "确认退出" }).click();
    await expect(leaveDialog.locator("[data-testid='request-id']")).toHaveText(/^req_/, { timeout: 10_000 });
    await page.getByRole("button", { name: "取消" }).click();
  });

  test("the switcher can switch organization from /members back to the overview", async ({
    page,
  }, testInfo) => {
    // A dedicated per-slot switcher (admin in its console org, owner of its
    // alt org) so the shared seed.switcher used by sidebar.spec.ts is untouched.
    const org = oneTimeSlot(loadSeed().console_orgs, testInfo, 3);
    await login(page, org.switcher);
    await page.goto("/members");
    const orgCard = page.getByRole("group", { name: "组织" });
    const switchButton = orgCard.getByRole("button", {
      name: new RegExp(`切换到 ${org.alt_org_name}`),
    });
    await expect(switchButton).toBeVisible();
    await switchButton.click();
    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByRole("banner").getByRole("heading", { level: 1 })).toHaveText("概览");
  });
});
