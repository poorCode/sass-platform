"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card, Label, ListBox, Select, Table } from "@heroui/react";
import {
  AlertDialog,
  ClearFiltersButton,
  EmptyState,
  FilterCapsule,
  FormField,
  InitialsAvatar,
  Modal,
  Pagination,
  RowActionButtons,
  SearchCapsule,
  Spinner,
  TitledCard,
  showSuccessToast,
  ErrorAlert,
} from "@/components/ui";
import { CheckIcon, CloseIcon, RefreshIcon, TrashIcon, WalletIcon } from "@/components/icons";
import {
  OneTimeSecretModal,
  StatusChip,
  useConsoleAction,
  type OneTimeSecret,
} from "@/components/console";
import { describeActionError, useSession } from "@/components/session/SessionProvider";
import type { WriteRequest } from "@/components/actions/useWriteAction";
import { cursorPager, serializeCursorTrail, type CursorPager } from "@/lib/cursorPagination";
import { formatPt, formatRole, formatTime } from "@/lib/format";
import {
  canApproveQuotaRequest,
  quotaRequestFilterOptions,
  quotaRequestHistoryHref,
  quotaRequestStatusLabel,
  QUOTA_REQUEST_STATUS_PENDING,
  type MembersQueryState,
} from "@/lib/quotaRequestModel";
import {
  avatarToneForEmail,
  canManageInvitations,
  canManageOrg,
  canManageOwner,
  canManagePersonalQuota,
  canSeeLastLogin,
  invitationStatusLabel,
  memberRoleOptions,
  memberStatusLabel,
  validateInviteForm,
  validateOrgName,
} from "@/lib/consoleModel";
import { microToPtInput, parsePtInputToMicro, resolvePersonalQuota } from "@/lib/personalModel";
import type { SessionResponse } from "@/lib/sessionModel";
import type {
  AdminQuotaRequestItem,
  InvitationCreatedResp,
  InvitationItem,
  MemberItem,
  OrgItem,
} from "@/lib/consoleTypes";

type ConsoleRole = "owner" | "admin" | "developer" | "viewer";

const ROLE_OPTIONS: { value: ConsoleRole; label: string }[] = [
  { value: "owner", label: "所有者" },
  { value: "admin", label: "管理员" },
  { value: "developer", label: "开发者" },
  { value: "viewer", label: "查看者" },
];

function roleLabel(role: string): string {
  return ROLE_OPTIONS.find((o) => o.value === role)?.label ?? formatRole(role);
}

/**
 * 成员与组织 client surface (console-ia §5.6): Organization card (rename,
 * switch org, leave org), members table (role Select — Owner role Owner-only,
 * remove with current password, last_login_at only when the role sees it) and
 * invitations table (create → one-time link + token, resend, revoke).
 */
export function MembersManager({
  session,
  org,
  members,
  memberQ,
  memberCursorTrail,
  memberNextCursor,
  invitations,
  invitationQ,
  invitationCursorTrail,
  invitationNextCursor,
  quotaRequests,
  quotaRequestStatus,
  quotaRequestCursorTrail,
  quotaRequestNextCursor,
}: {
  session: SessionResponse;
  org: OrgItem | null;
  members: MemberItem[];
  memberQ: string;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  memberCursorTrail: string[];
  memberNextCursor: string | null;
  invitations: InvitationItem[];
  invitationQ: string;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  invitationCursorTrail: string[];
  invitationNextCursor: string | null;
  quotaRequests: AdminQuotaRequestItem[];
  quotaRequestStatus: string;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  quotaRequestCursorTrail: string[];
  quotaRequestNextCursor: string | null;
}) {
  const role = session.role;
  const canManage = canManageInvitations(role);
  const canSeeLogin = canSeeLastLogin(role);
  const canManageQuota = canManagePersonalQuota(role);
  const [inviteOpen, setInviteOpen] = useState(false);
  const [secret, setSecret] = useState<OneTimeSecret | null>(null);
  const [memberDialog, setMemberDialog] = useState<
    | { member: MemberItem; kind: "remove" }
    | { member: MemberItem; kind: "role"; role: string }
    | { member: MemberItem; kind: "quota" }
    | null
  >(null);
  const roleAction = useConsoleAction();
  const router = useRouter();

  const memberPager = cursorPager(memberCursorTrail, memberNextCursor);
  const invitationPager = cursorPager(invitationCursorTrail, invitationNextCursor);
  const quotaRequestPager = cursorPager(quotaRequestCursorTrail, quotaRequestNextCursor);
  const currentQuery: MembersQueryState = {
    mq: memberQ,
    iq: invitationQ,
    mcursor: serializeCursorTrail(memberCursorTrail),
    icursor: serializeCursorTrail(invitationCursorTrail),
    rq_status: quotaRequestStatus,
    rcursor: serializeCursorTrail(quotaRequestCursorTrail),
  };
  const navigate = (updates: Partial<MembersQueryState>, opts: { replace?: boolean } = {}) => {
    const href = quotaRequestHistoryHref(currentQuery, updates);
    if (opts.replace) {
      router.replace(href);
    } else {
      router.push(href);
    }
  };

  const clearMemberSearch = () => navigate({ mq: "", mcursor: "" }, { replace: true });

  const changeMemberRole = async (member: MemberItem, nextRole: string) => {
    await roleAction.run(
      () =>
        roleAction.request<MemberItem>(`/members/${encodeURIComponent(member.id)}`, {
          method: "PATCH",
          body: { role: nextRole },
        }),
      { key: member.id, successMessage: "成员角色已更新" },
    );
  };

  return (
    <div className="flex flex-col gap-4">
      <OrganizationCard session={session} org={org} />

      <div className="flex items-center justify-between gap-3">
        <h2 className="text-base font-semibold leading-6 text-foreground">
          {`成员${members.length > 0 ? `（${members.length}）` : ""}`}
        </h2>
        {canManage ? (
          <Button size="sm" variant="primary" onPress={() => setInviteOpen(true)}>
            邀请成员
          </Button>
        ) : null}
      </div>

      <div role="search" aria-label="搜索成员" className="flex flex-wrap items-center gap-2">
        <SearchCapsule
          label="搜索成员邮箱"
          placeholder="输入成员邮箱"
          value={memberQ}
          onCommit={(next) => navigate({ mq: next, mcursor: "" }, { replace: true })}
        />
        {memberQ ? <ClearFiltersButton onClear={clearMemberSearch} /> : null}
      </div>

      {members.length === 0 ? (
        <div className="rounded-2xl bg-surface">
          {memberQ.trim() ? (
            <EmptyState
              title="没有符合条件的成员"
              description="请调整搜索关键词，或清除搜索查看全部成员。"
              action={
                <Button size="sm" variant="secondary" onPress={clearMemberSearch}>
                  清除筛选
                </Button>
              }
            />
          ) : (
            <EmptyState
              title="还没有成员"
              description="邀请第一位成员加入组织。"
              action={
                canManage ? (
                  <Button size="sm" variant="primary" onPress={() => setInviteOpen(true)}>
                    邀请成员
                  </Button>
                ) : undefined
              }
            />
          )}
        </div>
      ) : (
        <Table role="group" aria-label="成员列表 table">
          <Table.ScrollContainer role="group" aria-label="成员列表 table scroller">
            <Table.Content aria-label="成员列表" className="min-w-[980px]">
              <Table.Header>
                <Table.Column isRowHeader>成员</Table.Column>
                <Table.Column>角色</Table.Column>
                <Table.Column>状态</Table.Column>
                <Table.Column>加入时间</Table.Column>
                {canManageQuota ? <Table.Column>个人额度</Table.Column> : null}
                {canSeeLogin ? <Table.Column>最后登录</Table.Column> : null}
                <Table.Column className="text-end">操作</Table.Column>
              </Table.Header>
              <Table.Body>
                {members.map((member) => (
                  <MemberRow
                    key={member.id}
                    member={member}
                    session={session}
                    canSeeLogin={canSeeLogin}
                    canManageQuota={canManageQuota}
                    canManage={canManage}
                    canManageOwner={canManageOwner(role)}
                    pending={roleAction.pending}
                    error={roleAction.errorKey === member.id ? roleAction.error : null}
                    onRoleChange={(m, nextRole) => {
                      roleAction.clearError();
                      if (m.role === "owner" || nextRole === "owner") {
                        // Owner-role changes (grant or revoke) require the current password.
                        setMemberDialog({ member: m, kind: "role", role: nextRole });
                      } else {
                        void changeMemberRole(m, nextRole);
                      }
                    }}
                    onSetQuota={(m) => {
                      roleAction.clearError();
                      setMemberDialog({ member: m, kind: "quota" });
                    }}
                    onRemove={(m) => {
                      roleAction.clearError();
                      setMemberDialog({ member: m, kind: "remove" });
                    }}
                  />
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      )}

      <Pagination
        totalPages={memberPager.totalPages}
        page={memberPager.page}
        onPageChange={(next) =>
          navigate({
            mcursor: memberPager.cursorForPage(next),
          })
        }
        ariaLabel="成员列表分页"
      />

      <InvitationsCard
        canManage={canManage}
        canManageOwner={canManageOwner(role)}
        invitations={invitations}
        q={invitationQ}
        onSearch={(next) => navigate({ iq: next, icursor: "" }, { replace: true })}
        onClearSearch={() => navigate({ iq: "", icursor: "" }, { replace: true })}
        pager={invitationPager}
        onPageChange={(next) =>
          navigate({
            icursor: invitationPager.cursorForPage(next),
          })
        }
        onResend={(resp) => {
          setSecret({
            title: "邀请已重新发送",
            label: "新邀请链接",
            secret: resp.invite_link,
            extra: [{ label: "一次性令牌", value: resp.token, copyLabel: "复制一次性令牌" }],
            note: `旧链接已失效。请自行将新链接发送给 ${resp.invitation.email}（平台不会发送邮件）。仅显示这一次。`,
          });
        }}
      />

      {canManageQuota ? (
        <QuotaRequestsCard
          callerUserID={session.user.id}
          requests={quotaRequests}
          status={quotaRequestStatus}
          pager={quotaRequestPager}
          onPageChange={(next) =>
            navigate({
              rcursor: quotaRequestPager.cursorForPage(next),
            })
          }
          onStatusChange={(next) =>
            navigate({
              // The default filter is pending and is omitted from the URL.
              rq_status: next === QUOTA_REQUEST_STATUS_PENDING ? "" : next,
              rcursor: "",
            })
          }
        />
      ) : null}

      {inviteOpen ? (
        <InviteDialog
          callerRole={role}
          onOpenChange={setInviteOpen}
          onCreated={(resp) => {
            setInviteOpen(false);
            setSecret({
              title: "邀请已创建",
              label: "邀请链接",
              secret: resp.invite_link,
              extra: [{ label: "一次性令牌", value: resp.token, copyLabel: "复制一次性令牌" }],
              note: `请自行将邀请链接发送给 ${resp.invitation.email}（平台不会发送邮件）。链接仅显示这一次。`,
            });
          }}
        />
      ) : null}

      {memberDialog?.kind === "remove" ? (
        <ConfirmWithPasswordDialog
          key={`remove:${memberDialog.member.id}`}
          title={`移除成员 ${memberDialog.member.email}？`}
          description="移除后该成员将立即失去当前组织的访问权限；请输入当前密码确认。"
          confirmLabel="确认移除"
          onOpenChange={(open) => {
            if (!open) setMemberDialog(null);
          }}
          request={(request, password) =>
            request(`/members/${encodeURIComponent(memberDialog.member.id)}`, {
              method: "DELETE",
              body: { password },
            })
          }
          successMessage="成员已移除"
          onSuccess={() => setMemberDialog(null)}
        />
      ) : null}

      {memberDialog?.kind === "quota" ? (
        <SetPersonalQuotaDialog
          key={`quota:${memberDialog.member.id}`}
          member={memberDialog.member}
          onOpenChange={(open) => {
            if (!open) setMemberDialog(null);
          }}
          onSaved={() => setMemberDialog(null)}
        />
      ) : null}

      {memberDialog?.kind === "role" ? (
        <ConfirmWithPasswordDialog
          key={`role:${memberDialog.member.id}:${memberDialog.role}`}
          title={
            memberDialog.role === "owner"
              ? `将 ${memberDialog.member.email} 设为所有者？`
              : `变更所有者角色：${memberDialog.member.email}`
          }
          description={
            memberDialog.role === "owner"
              ? "所有者拥有组织全部权限（含授予/撤销所有者）；请输入当前密码确认。"
              : `将该所有者降级为「${roleLabel(memberDialog.role)}」；请输入当前密码确认。`
          }
          confirmLabel="确认变更"
          onOpenChange={(open) => {
            if (!open) setMemberDialog(null);
          }}
          request={(request, password) =>
            request(`/members/${encodeURIComponent(memberDialog.member.id)}`, {
              method: "PATCH",
              body: { role: memberDialog.role, password },
            })
          }
          successMessage="成员角色已更新"
          onSuccess={() => setMemberDialog(null)}
        />
      ) : null}

      <OneTimeSecretModal secret={secret} onClose={() => setSecret(null)} />
    </div>
  );
}

// ---------------------------------------------------------------------------
// Organization card: rename, switch org, leave org
// ---------------------------------------------------------------------------

function OrganizationCard({ session, org }: { session: SessionResponse; org: OrgItem | null }) {
  const { switchOrg } = useSession();
  const router = useRouter();
  const renameAction = useConsoleAction();
  const leaveAction = useConsoleAction();
  const saving = renameAction.pending;
  const error = renameAction.error;
  const [name, setName] = useState(org?.name ?? session.current_org.name);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [leaveOpen, setLeaveOpen] = useState(false);
  const [switching, setSwitching] = useState<string | null>(null);
  const [switchError, setSwitchError] = useState<string | null>(null);

  const canManage = canManageOrg(session.role);
  const otherOrgs = session.orgs.filter((o) => o.id !== session.current_org.id);

  const saveName = async () => {
    const validation = validateOrgName(name);
    if (validation) {
      setFieldError(validation);
      return;
    }
    const outcome = await renameAction.run(
      () => renameAction.request<OrgItem>("/org", { method: "PATCH", body: { name: name.trim() } }),
      { successMessage: "组织名称已保存" },
    );
    if (outcome.kind === "error" && outcome.error.param === "name") {
      setFieldError(outcome.error.message);
    }
  };

  const switchTo = async (orgId: string) => {
    if (switching) return;
    setSwitching(orgId);
    setSwitchError(null);
    try {
      await switchOrg(orgId);
      showSuccessToast("已切换组织");
    } catch (err) {
      setSwitchError(describeActionError(err));
    } finally {
      setSwitching(null);
    }
  };

  const doLeave = async () => {
    const outcome = await leaveAction.run(
      () => leaveAction.request("/members/leave", { method: "POST" }),
      {
        successMessage: "已退出组织",
        refresh: false,
        onSuccess: () => {
          setLeaveOpen(false);
          router.replace("/");
          router.refresh();
        },
      },
    );
    if (outcome.kind === "error") throw new Error("leave failed");
    if (outcome.kind === "session_expired") setLeaveOpen(false);
  };

  return (
    <TitledCard title="组织">
      <Card.Content className="flex flex-col gap-4">
        <div className="flex flex-wrap items-end gap-3">
          <FormField
            label="组织名称"
            name="org-name"
            value={name}
            onValueChange={(value) => {
              setName(value);
              setFieldError(null);
            }}
            error={fieldError}
            isDisabled={!canManage || saving}
            className="min-w-[220px] flex-1"
          />
          {canManage ? (
            <Button size="sm" isDisabled={saving} onPress={() => void saveName()}>
              {saving ? (
                <>
                  <Spinner size="sm" label="保存中" />
                  保存中…
                </>
              ) : (
                "保存名称"
              )}
            </Button>
          ) : null}
        </div>
        {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}

        {otherOrgs.length > 0 ? (
          <div className="flex flex-col gap-2">
            <span className="text-sm font-medium text-foreground">切换组织</span>
            <div className="flex flex-wrap gap-2">
              {otherOrgs.map((other) => (
                <Button
                  key={other.id}
                  size="sm"
                  variant="secondary"
                  isDisabled={switching !== null}
                  onPress={() => void switchTo(other.id)}
                >
                  {switching === other.id ? (
                    <>
                      <Spinner size="sm" label="切换中" />
                      切换中…
                    </>
                  ) : (
                    `切换到 ${other.name}（${formatRole(other.role)}）`
                  )}
                </Button>
              ))}
            </div>
            {switchError ? <p className="text-xs text-danger">{switchError}</p> : null}
          </div>
        ) : null}

        <div className="flex flex-wrap items-center justify-between gap-2 border-t border-separator pt-3">
          <p className="text-xs leading-5 text-muted">
            退出当前组织后需要其他成员重新邀请才能加入；最后一名所有者不能退出。
          </p>
          <Button
            size="sm"
            variant="danger-soft"
            onPress={() => setLeaveOpen(true)}
            isDisabled={leaveAction.pending}
          >
            退出组织
          </Button>
        </div>
        {leaveAction.error ? (
          <ErrorAlert message={leaveAction.error.message} requestId={leaveAction.error.requestId} />
        ) : null}
      </Card.Content>

      <AlertDialog
        isOpen={leaveOpen}
        onOpenChange={setLeaveOpen}
        title={`确认退出组织「${org?.name ?? session.current_org.name}」？`}
        confirmLabel="确认退出"
        confirmVariant="danger"
        status="danger"
        onConfirm={doLeave}
      >
        <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
          <p>退出后将失去该组织的全部访问权限；如果你是最后一名所有者，该操作会被拒绝。</p>
          {leaveAction.error ? (
            <ErrorAlert message={leaveAction.error.message} requestId={leaveAction.error.requestId} />
          ) : null}
        </div>
      </AlertDialog>
    </TitledCard>
  );
}

// ---------------------------------------------------------------------------
// Members table row
// ---------------------------------------------------------------------------

function MemberRow({
  member,
  session,
  canSeeLogin,
  canManageQuota,
  canManage,
  canManageOwner,
  pending,
  error,
  onRoleChange,
  onSetQuota,
  onRemove,
}: {
  member: MemberItem;
  session: SessionResponse;
  canSeeLogin: boolean;
  canManageQuota: boolean;
  canManage: boolean;
  canManageOwner: boolean;
  pending: boolean;
  error: { message: string; requestId: string | null } | null;
  onRoleChange: (member: MemberItem, nextRole: string) => void;
  onSetQuota: (member: MemberItem) => void;
  onRemove: (member: MemberItem) => void;
}) {
  const isSelf = member.user_id === session.user.id;
  const options = memberRoleOptions(session.role).filter(
    (r) => r !== "owner" || canManageOwner,
  );
  // Non-owner role changes are Owner/Admin; granting/revoking Owner is Owner-only.
  const selectable = options.length > 0 && (member.role !== "owner" || canManageOwner);

  return (
    <Table.Row id={member.id}>
      <Table.Cell>
        <span className="flex items-center gap-2">
          <InitialsAvatar
            initials={member.email.slice(0, 1).toUpperCase()}
            tone={avatarToneForEmail(member.email)}
          />
          <span className="min-w-0">
            <span className="block truncate text-sm font-medium text-foreground">
              {member.email}
              {isSelf ? <span className="ml-1 text-xs text-muted">（我）</span> : null}
            </span>
          </span>
        </span>
      </Table.Cell>
      <Table.Cell>
        {selectable && !isSelf ? (
          <Select
            className="w-[120px]"
            aria-label={`角色：${member.email}`}
            selectedKey={member.role}
            isDisabled={pending}
            onSelectionChange={(key) => {
              if (key === null) return;
              const next = String(key);
              if (next === member.role) return;
              onRoleChange(member, next);
            }}
          >
            <Label className="sr-only">角色</Label>
            <Select.Trigger>
              <Select.Value />
              <Select.Indicator />
            </Select.Trigger>
            <Select.Popover>
              <ListBox aria-label="角色选项">
                {ROLE_OPTIONS.filter((o) => options.includes(o.value)).map((option) => (
                  <ListBox.Item key={option.value} id={option.value} textValue={option.label}>
                    {option.label}
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                ))}
              </ListBox>
            </Select.Popover>
          </Select>
        ) : (
          <span className="text-sm">{formatRole(member.role)}</span>
        )}
      </Table.Cell>
      <Table.Cell>
        <StatusChip
          label={memberStatusLabel(member.status)}
          tone={member.status === "active" ? "success" : "default"}
        />
      </Table.Cell>
      <Table.Cell className="text-sm text-muted">{formatTime(member.joined_at)}</Table.Cell>
      {canManageQuota ? (
        <Table.Cell className="text-sm">
          {member.personal_quota ? (
            <MemberPersonalQuotaCell member={member} />
          ) : (
            <span className="text-muted">—</span>
          )}
        </Table.Cell>
      ) : null}
      {canSeeLogin ? (
        <Table.Cell className="text-sm text-muted">
          {member.last_login_at ? formatTime(member.last_login_at) : "从未登录"}
        </Table.Cell>
      ) : null}
      <Table.Cell>
        <div className="flex justify-end">
          {canManage && (canManageQuota || !isSelf) ? (
            <RowActionButtons
              actions={[
                ...(canManageQuota
                  ? [
                      {
                        label: "设置额度",
                        icon: <WalletIcon />,
                        onPress: () => onSetQuota(member),
                      },
                    ]
                  : []),
                ...(!isSelf
                  ? [
                      {
                        label: "移除",
                        icon: <TrashIcon />,
                        tone: "danger" as const,
                        onPress: () => onRemove(member),
                      },
                    ]
                  : []),
              ]}
            />
          ) : (
            <span className="text-xs text-muted">{isSelf ? "当前账号" : "只读"}</span>
          )}
        </div>
        {error ? (
          <div className="mt-2">
            <ErrorAlert message={error.message} requestId={error.requestId} />
          </div>
        ) : null}
      </Table.Cell>
    </Table.Row>
  );
}

function ConfirmWithPasswordDialog({
  title,
  description,
  confirmLabel,
  onOpenChange,
  request,
  successMessage,
  onSuccess,
}: {
  title: string;
  description: string;
  confirmLabel: string;
  onOpenChange: (open: boolean) => void;
  request: (request: WriteRequest, password: string) => Promise<unknown>;
  successMessage: string;
  onSuccess: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [password, setPassword] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);

  const submit = async () => {
    if (!password) {
      setFieldError("请输入当前密码");
      return;
    }
    const outcome = await action.run(() => request(action.request, password), {
      successMessage,
      onSuccess: () => onSuccess(),
    });
    if (outcome.kind === "session_expired") {
      onOpenChange(false);
      return;
    }
    if (outcome.kind === "error") {
      const { param, message } = outcome.error;
      if (param === "password" || message === "邮箱或密码错误") {
        setFieldError(message);
      }
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title={title}
      description={description}
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button variant="danger" isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="提交中" />
                提交中…
              </>
            ) : (
              confirmLabel
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <FormField
          label="当前密码"
          name="confirm-password"
          type="password"
          autoComplete="current-password"
          value={password}
          onValueChange={(value) => {
            setPassword(value);
            setFieldError(null);
          }}
          error={fieldError}
          isRequired
          isDisabled={submitting}
        />
        {error && !fieldError ? (
          <ErrorAlert message={error.message} requestId={error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// Invitations card and invite dialog
// ---------------------------------------------------------------------------

function InvitationsCard({
  canManage,
  canManageOwner,
  invitations,
  q,
  onSearch,
  onClearSearch,
  pager,
  onPageChange,
  onResend,
}: {
  canManage: boolean;
  canManageOwner: boolean;
  invitations: InvitationItem[];
  q: string;
  onSearch: (next: string) => void;
  onClearSearch: () => void;
  pager: CursorPager;
  onPageChange: (page: number) => void;
  onResend: (resp: InvitationCreatedResp) => void;
}) {
  const action = useConsoleAction();
  const [revokeTarget, setRevokeTarget] = useState<InvitationItem | null>(null);
  const pendingResend = action.pendingKey;
  const pendingRevoke = action.pending && action.pendingKey === "";
  const rowError =
    action.errorKey !== null && action.error !== null
      ? { invitationId: action.errorKey, message: action.error.message, requestId: action.error.requestId }
      : null;

  const resend = async (invitation: InvitationItem) => {
    const outcome = await action.run(
      () =>
        action.request<InvitationCreatedResp>(
          `/invitations/${encodeURIComponent(invitation.id)}/resend`,
          { method: "POST" },
        ),
      { key: invitation.id, successMessage: "邀请已重新生成", onSuccess: (resp) => onResend(resp) },
    );
    if (outcome.kind === "session_expired") return;
  };

  const confirmRevoke = async () => {
    if (!revokeTarget) return;
    const outcome = await action.run(
      () =>
        action.request(`/invitations/${encodeURIComponent(revokeTarget.id)}`, {
          method: "DELETE",
        }),
      { successMessage: "邀请已撤销" },
    );
    if (outcome.ok) {
      setRevokeTarget(null);
      return;
    }
    if (outcome.kind === "session_expired") {
      setRevokeTarget(null);
      return;
    }
    if (outcome.kind === "error") {
      // Keep the AlertDialog open; the error is rendered inline inside it.
      throw new Error("revoke failed");
    }
  };

  return (
    <>
    <h2 className="text-base font-semibold leading-6 text-foreground">
      {`邀请${invitations.length > 0 ? `（${invitations.length}）` : ""}`}
    </h2>
    <div role="search" aria-label="搜索邀请" className="flex flex-wrap items-center gap-2">
      <SearchCapsule
        label="搜索邀请邮箱"
        placeholder="输入邀请邮箱"
        value={q}
        onCommit={onSearch}
      />
      {q ? <ClearFiltersButton onClear={onClearSearch} /> : null}
    </div>
    {invitations.length === 0 ? (
      <div className="rounded-2xl bg-surface">
        {q.trim() ? (
          <EmptyState
            title="没有符合条件的邀请"
            description="请调整搜索关键词，或清除搜索查看全部邀请。"
            action={
              <Button size="sm" variant="secondary" onPress={onClearSearch}>
                清除筛选
              </Button>
            }
          />
        ) : (
          <EmptyState
            title="还没有邀请记录"
            description="创建邀请后会生成一次性邀请链接，请自行发送给对方（平台不会发送邮件）。"
          />
        )}
      </div>
    ) : (
      <Table role="group" aria-label="邀请列表 table">
        <Table.ScrollContainer role="group" aria-label="邀请列表 table scroller">
          <Table.Content aria-label="邀请列表" className="min-w-[720px]">
            <Table.Header>
              <Table.Column isRowHeader>邮箱</Table.Column>
              <Table.Column>角色</Table.Column>
              <Table.Column>状态</Table.Column>
              <Table.Column>过期时间</Table.Column>
              {canManage ? <Table.Column className="text-end">操作</Table.Column> : null}
            </Table.Header>
            <Table.Body>
              {invitations.map((inv) => (
                <InvitationRow
                  key={inv.id}
                  invitation={inv}
                  canManage={canManage}
                  canManageOwner={canManageOwner}
                  pending={pendingResend === inv.id}
                  error={rowError?.invitationId === inv.id ? rowError : null}
                  onResend={() => void resend(inv)}
                  onRevoke={() => {
                    action.clearError();
                    setRevokeTarget(inv);
                  }}
                />
              ))}
            </Table.Body>
          </Table.Content>
        </Table.ScrollContainer>
      </Table>
    )}
    <Pagination
      totalPages={pager.totalPages}
      page={pager.page}
      onPageChange={onPageChange}
      ariaLabel="邀请列表分页"
    />
    {revokeTarget ? (
      <AlertDialog
        isOpen
        onOpenChange={(open) => {
          if (!open && !pendingRevoke) setRevokeTarget(null);
        }}
        title={`确认撤销对 ${revokeTarget.email} 的邀请？`}
        confirmLabel="确认撤销"
        confirmVariant="danger"
        status="danger"
        onConfirm={confirmRevoke}
      >
        <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
          <p>撤销后该邀请链接立即失效，如需再次邀请请重新创建。</p>
          {pendingRevoke ? <Spinner size="sm" label="提交中" /> : null}
          {rowError ? (
            <ErrorAlert message={rowError.message} requestId={rowError.requestId} />
          ) : null}
        </div>
      </AlertDialog>
    ) : null}
    </>
  );
}

function InvitationRow({
  invitation,
  canManage,
  canManageOwner,
  pending,
  error,
  onResend,
  onRevoke,
}: {
  invitation: InvitationItem;
  canManage: boolean;
  canManageOwner: boolean;
  pending: boolean;
  error: { message: string; requestId: string | null } | null;
  onResend: () => void;
  onRevoke: () => void;
}) {
  const isPending = invitation.status === "pending";
  const ownerInvite = invitation.role === "owner";
  const canAct = canManage && isPending && (!ownerInvite || canManageOwner);

  return (
    <Table.Row id={invitation.id}>
      <Table.Cell className="text-sm">{invitation.email}</Table.Cell>
      <Table.Cell className="text-sm">{formatRole(invitation.role)}</Table.Cell>
      <Table.Cell>
        <StatusChip
          label={invitationStatusLabel(invitation.status)}
          tone={
            invitation.status === "pending"
              ? "accent"
              : invitation.status === "accepted"
                ? "success"
                : "default"
          }
        />
      </Table.Cell>
      <Table.Cell className="text-sm text-muted">{formatTime(invitation.expires_at)}</Table.Cell>
      {canManage ? (
        <Table.Cell>
          <div className="flex justify-end">
            {canAct ? (
              <RowActionButtons
                actions={[
                  {
                    label: "重发",
                    icon: <RefreshIcon />,
                    isDisabled: pending,
                    onPress: onResend,
                  },
                  {
                    label: "撤销",
                    icon: <TrashIcon />,
                    tone: "danger",
                    onPress: onRevoke,
                  },
                ]}
              />
            ) : (
              <span className="text-xs text-muted">—</span>
            )}
          </div>
          {error ? (
            <div className="mt-2">
              <ErrorAlert message={error.message} requestId={error.requestId} />
            </div>
          ) : null}
        </Table.Cell>
      ) : null}
    </Table.Row>
  );
}

function InviteDialog({
  callerRole,
  onOpenChange,
  onCreated,
}: {
  callerRole: string;
  onOpenChange: (open: boolean) => void;
  onCreated: (resp: InvitationCreatedResp) => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<string>("developer");
  const [fieldErrors, setFieldErrors] = useState<{ email?: string; role?: string }>({});
  const canGrantOwner = canManageOwner(callerRole);
  const roleOptions = ROLE_OPTIONS.filter((o) => o.value !== "owner" || canGrantOwner);

  const submit = async () => {
    const errors = validateInviteForm({ email, role });
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      action.reportError("请修正表单中标红的字段");
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<InvitationCreatedResp>("/invitations", {
          method: "POST",
          body: { email: email.trim(), role },
        }),
      { successMessage: "邀请已创建", onSuccess: (resp) => onCreated(resp) },
    );
    if (outcome.kind === "session_expired") {
      onOpenChange(false);
      return;
    }
    if (outcome.kind === "error" && outcome.error.param) {
      const { param, message } = outcome.error;
      if (param === "email") setFieldErrors({ email: message });
      if (param === "role") setFieldErrors({ role: message });
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title="邀请成员"
      description="创建邀请后会生成一次性邀请链接与令牌，需自行发送给对方（平台不会发送邮件）。"
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="创建中" />
                创建中…
              </>
            ) : (
              "创建邀请"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <FormField
          label="邮箱"
          name="invite-email"
          type="email"
          placeholder="member@example.com"
          value={email}
          onValueChange={(value) => {
            setEmail(value);
            setFieldErrors((prev) => ({ ...prev, email: undefined }));
          }}
          error={fieldErrors.email}
          isRequired
          isDisabled={submitting}
        />
        <Select
          className="w-full"
          aria-label="角色"
          selectedKey={role}
          isDisabled={submitting}
          onSelectionChange={(key) => {
            if (key === null) return;
            setRole(String(key));
            setFieldErrors((prev) => ({ ...prev, role: undefined }));
          }}
        >
          <Label>角色</Label>
          <Select.Trigger>
            <Select.Value />
            <Select.Indicator />
          </Select.Trigger>
          <Select.Popover>
            <ListBox aria-label="角色选项">
              {roleOptions.map((option) => (
                <ListBox.Item key={option.value} id={option.value} textValue={option.label}>
                  {option.label}
                  <ListBox.ItemIndicator />
                </ListBox.Item>
              ))}
            </ListBox>
          </Select.Popover>
        </Select>
        {fieldErrors.role ? (
          <p role="alert" className="text-xs text-danger">
            {fieldErrors.role}
          </p>
        ) : null}
        {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </div>
    </Modal>
  );
}


// ---------------------------------------------------------------------------
// Personal quota column cell + set-quota dialog (Owner/Admin only)
// ---------------------------------------------------------------------------

function MemberPersonalQuotaCell({ member }: { member: MemberItem }) {
  const quota = member.personal_quota;
  const pendingRequest = member.pending_quota_request ?? null;
  if (!quota && !pendingRequest) return <span className="text-muted">—</span>;
  const d = quota ? resolvePersonalQuota(quota) : null;
  return (
    <span
      data-testid={`member-personal-quota-${member.user_id}`}
      className="flex flex-col gap-0.5"
    >
      {d ? (
        <>
          <span className="flex items-center gap-1.5">
            <span
              data-testid={`member-personal-quota-limit-${member.user_id}`}
              className={d.exhausted ? "font-medium text-danger" : "font-medium text-foreground"}
            >
              {d.monthlyText}
            </span>
            <span
              data-testid={`member-personal-quota-source-${member.user_id}`}
              className="rounded bg-default px-1.5 py-0.5 text-[11px] leading-4 text-muted"
            >
              {d.sourceLabel}
            </span>
          </span>
          <span
            data-testid={`member-personal-quota-used-${member.user_id}`}
            className="text-xs text-muted"
          >
            {`本月已用 ${d.usedText}`}
          </span>
        </>
      ) : null}
      {pendingRequest ? (
        <span
          data-testid={`member-pending-quota-request-${member.user_id}`}
          className="text-xs font-medium text-accent"
        >
          {`申请升至 ${formatPt(pendingRequest.requested_pt_micro)} pt`}
        </span>
      ) : null}
    </span>
  );
}

/**
 * 设置个人额度 dialog (console-ia §5.6, ADR-0023): input the monthly quota
 * in pt (decimal up to 6 places, converted to micro-pt), 0 = 禁止调用; shows
 * the current effective quota and source; submits PATCH
 * /members/:id/personal-quota → success Toast + router.refresh(). Errors use
 * useConsoleAction (message + copyable request_id).
 */
function SetPersonalQuotaDialog({
  member,
  onOpenChange,
  onSaved,
}: {
  member: MemberItem;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const current = member.personal_quota;
  const [value, setValue] = useState(current ? microToPtInput(current.monthly_pt_micro) : "");
  const [fieldError, setFieldError] = useState<string | null>(null);
  const action = useConsoleAction();
  const currentDisplay = current ? resolvePersonalQuota(current) : null;

  const submit = async () => {
    const parsed = parsePtInputToMicro(value);
    if ("error" in parsed && parsed.error) {
      setFieldError(parsed.error);
      return;
    }
    if (parsed.micro === undefined) return;
    await action.run(
      () =>
        action.request<MemberItem>(`/members/${encodeURIComponent(member.id)}/personal-quota`, {
          method: "PATCH",
          body: { monthly_pt_micro: parsed.micro },
        }),
      { successMessage: "个人额度已更新", onSuccess: () => onSaved() },
    );
  };

  return (
    <Modal
      isOpen
      onOpenChange={(open) => {
        if (!action.pending) onOpenChange(open);
      }}
      title="设置个人额度"
      description={`为 ${member.email} 设置月度个人额度（单位 pt，1 pt = 1 USD 的微单位）。`}
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={action.pending}>
            取消
          </Button>
          <Button isDisabled={action.pending} onPress={() => void submit()}>
            {action.pending ? (
              <>
                <Spinner size="sm" label="保存中" />
                保存中…
              </>
            ) : (
              "保存额度"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        {currentDisplay ? (
          <dl className="flex flex-col gap-1 rounded-xl bg-default/60 p-3 text-sm">
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted">当前生效额度</dt>
              <dd className="font-medium text-foreground" data-testid="set-quota-current">
                {`${currentDisplay.monthlyText}（${currentDisplay.sourceLabel}）`}
              </dd>
            </div>
            <div className="flex items-center justify-between gap-3">
              <dt className="text-muted">本月已用</dt>
              <dd className="text-foreground" data-testid="set-quota-used">
                {currentDisplay.usedText}
              </dd>
            </div>
          </dl>
        ) : null}
        <FormField
          label="月额度（pt）"
          name="monthly-pt"
          placeholder="200.00"
          value={value}
          onValueChange={(next) => {
            setValue(next);
            setFieldError(null);
            action.clearError();
          }}
          error={fieldError}
          description="设为 0 表示禁止调用；修改即时生效，降低额度不会中断进行中的请求。"
          isRequired
          isDisabled={action.pending}
        />
        {action.error ? (
          <ErrorAlert message={action.error.message} requestId={action.error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// 提额申请 section (Owner/Admin only): status filter + approve / reject
// ---------------------------------------------------------------------------

/**
 * 「提额申请」 section on `/members` (console-ia §5.6, GLOSSARY.md Quota
 * Request): plain block heading (「提额申请（N）」) + status filter capsule
 * (`?rq_status=`, default pending; all = 全部) + table (申请人、期望额度 pt、
 * 理由、提交时间、操作「批准 / 拒绝」 icon buttons with Tooltip) + cursor
 * pagination (`?rcursor=`). The caller's own pending request disables both
 * actions with a「不能审批自己的申请」hint.
 */
function QuotaRequestsCard({
  callerUserID,
  requests,
  status,
  pager,
  onPageChange,
  onStatusChange,
}: {
  callerUserID: string;
  requests: AdminQuotaRequestItem[];
  status: string;
  pager: CursorPager;
  onPageChange: (page: number) => void;
  onStatusChange: (next: string) => void;
}) {
  const approveAction = useConsoleAction();
  const pendingApprove = approveAction.pending;
  const [approveTarget, setApproveTarget] = useState<AdminQuotaRequestItem | null>(null);
  const [rejectTarget, setRejectTarget] = useState<AdminQuotaRequestItem | null>(null);

  const approve = async () => {
    if (!approveTarget) return;
    const outcome = await approveAction.run(
      () =>
        approveAction.request<AdminQuotaRequestItem>(
          `/quota-requests/${encodeURIComponent(approveTarget.request_id)}/approve`,
          { method: "POST" },
        ),
      { key: approveTarget.request_id, successMessage: "提额申请已批准" },
    );
    if (outcome.ok) {
      setApproveTarget(null);
      return;
    }
    if (outcome.kind === "session_expired") {
      setApproveTarget(null);
      return;
    }
    if (outcome.kind === "error") {
      // Keep the AlertDialog open; the error is rendered inline inside it.
      throw new Error("approve failed");
    }
  };

  return (
    <>
      <h2
        data-testid="quota-requests-heading"
        className="text-base font-semibold leading-6 text-foreground"
      >
        {`提额申请${requests.length > 0 ? `（${requests.length}）` : ""}`}
      </h2>
      <div role="search" aria-label="筛选提额申请" className="flex flex-wrap items-center gap-2">
        <FilterCapsule
          name="状态"
          ariaLabel="提额申请状态筛选"
          value={status}
          options={quotaRequestFilterOptions()}
          active={status !== QUOTA_REQUEST_STATUS_PENDING}
          onChange={onStatusChange}
        />
        {status !== QUOTA_REQUEST_STATUS_PENDING ? (
          <ClearFiltersButton onClear={() => onStatusChange(QUOTA_REQUEST_STATUS_PENDING)} />
        ) : null}
      </div>

      {requests.length === 0 ? (
        <div className="rounded-2xl bg-surface">
          <EmptyState
            title="没有符合条件的提额申请"
            description={
              status === QUOTA_REQUEST_STATUS_PENDING
                ? "当前没有待审批的提额申请；成员在「个人额度」页提交后会显示在这里。"
                : "当前状态筛选下没有记录，请切换状态查看。"
            }
          />
        </div>
      ) : (
        <Table role="group" aria-label="提额申请列表 table">
          <Table.ScrollContainer role="group" aria-label="提额申请列表 table scroller">
            <Table.Content aria-label="提额申请列表" className="min-w-[860px]">
              <Table.Header>
                <Table.Column isRowHeader>申请人</Table.Column>
                <Table.Column>期望额度</Table.Column>
                <Table.Column>理由</Table.Column>
                <Table.Column>提交时间</Table.Column>
                <Table.Column className="text-end">操作</Table.Column>
              </Table.Header>
              <Table.Body>
                {requests.map((item) => (
                  <QuotaRequestRow
                    key={item.request_id}
                    item={item}
                    callerUserID={callerUserID}
                    error={
                      approveAction.errorKey === item.request_id && approveAction.error
                        ? { message: approveAction.error.message, traceRequestId: approveAction.error.requestId }
                        : null
                    }
                    onApprove={() => {
                      approveAction.clearError();
                      setApproveTarget(item);
                    }}
                    onReject={() => {
                      approveAction.clearError();
                      setRejectTarget(item);
                    }}
                  />
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      )}
      <Pagination
        totalPages={pager.totalPages}
        page={pager.page}
        onPageChange={onPageChange}
        ariaLabel="提额申请列表分页"
      />

      {approveTarget ? (
        <AlertDialog
          isOpen
          onOpenChange={(open) => {
            if (!open && !pendingApprove) setApproveTarget(null);
          }}
          title={`批准 ${approveTarget.email} 的提额申请？`}
          confirmLabel="确认批准"
          confirmVariant="primary"
          status="accent"
          isDismissDisabled={pendingApprove}
          onConfirm={approve}
        >
          <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
            <p>
              {`将该成员的个人额度设为 ${formatPt(approveTarget.requested_pt_micro)} pt，即时生效。`}
            </p>
            <p>批准后不能修改审批金额；如需不同额度，可拒绝后直接设置成员额度。</p>
            {pendingApprove ? <Spinner size="sm" label="提交中" /> : null}
            {approveAction.error ? (
              <ErrorAlert
                message={approveAction.error.message}
                requestId={approveAction.error.requestId}
              />
            ) : null}
          </div>
        </AlertDialog>
      ) : null}

      {rejectTarget ? (
        <RejectQuotaRequestDialog
          item={rejectTarget}
          onOpenChange={(open) => {
            if (!open) setRejectTarget(null);
          }}
          onRejected={() => setRejectTarget(null)}
        />
      ) : null}
    </>
  );
}

function QuotaRequestRow({
  item,
  callerUserID,
  error,
  onApprove,
  onReject,
}: {
  item: AdminQuotaRequestItem;
  callerUserID: string;
  error: { message: string; traceRequestId: string | null } | null;
  onApprove: () => void;
  onReject: () => void;
}) {
  const actionable = canApproveQuotaRequest(item, callerUserID);
  const isOwn = item.user_id === callerUserID;
  const note = item.decision_note?.trim() ? item.decision_note : null;
  return (
    <Table.Row id={item.request_id} data-testid={`quota-request-row-${item.request_id}`}>
      <Table.Cell className="text-sm">
        <span className="flex flex-col gap-0.5">
          <span className="font-medium text-foreground">
            {item.email}
            {isOwn ? <span className="ml-1 text-xs text-muted">（我）</span> : null}
          </span>
          <StatusChip
            label={quotaRequestStatusLabel(item.status)}
            tone={item.status === "pending" ? "warning" : item.status === "approved" ? "success" : item.status === "rejected" ? "danger" : "default"}
          />
        </span>
      </Table.Cell>
      <Table.Cell className="text-sm font-medium">
        {`${formatPt(item.requested_pt_micro)} pt`}
      </Table.Cell>
      <Table.Cell className="max-w-[320px] text-sm">
        <span className="flex flex-col gap-0.5">
          <span className="break-words text-foreground">{item.reason}</span>
          {note ? (
            <span className="break-words text-xs text-muted">{`审批备注：${note}`}</span>
          ) : null}
        </span>
      </Table.Cell>
      <Table.Cell className="text-sm text-muted">{formatTime(item.created_at)}</Table.Cell>
      <Table.Cell>
        <div className="flex items-center justify-end gap-3">
          {isOwn && item.status === "pending" ? (
            <span
              data-testid={`quota-request-self-hint-${item.request_id}`}
              className="text-xs text-muted"
            >
              不能审批自己的申请
            </span>
          ) : null}
          <RowActionButtons
            actions={[
              {
                label: "批准",
                icon: <CheckIcon />,
                isDisabled: !actionable,
                onPress: actionable ? onApprove : undefined,
              },
              {
                label: "拒绝",
                icon: <CloseIcon />,
                tone: "danger",
                isDisabled: !actionable,
                onPress: actionable ? onReject : undefined,
              },
            ]}
          />
        </div>
        {error ? (
          <div className="mt-2">
            <ErrorAlert message={error.message} requestId={error.traceRequestId} />
          </div>
        ) : null}
      </Table.Cell>
    </Table.Row>
  );
}

/**
 * 拒绝提额申请 dialog: optional 备注 (≤ 500 characters with counter) →
 * POST /quota-requests/:id/reject → Toast + refresh; the member's quota is
 * unchanged.
 */
function RejectQuotaRequestDialog({
  item,
  onOpenChange,
  onRejected,
}: {
  item: AdminQuotaRequestItem;
  onOpenChange: (open: boolean) => void;
  onRejected: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [note, setNote] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);
  const noteLength = [...note].length;

  const submit = async () => {
    const trimmed = note.trim();
    if ([...trimmed].length > 500) {
      setFieldError("备注不能超过 500 个字符");
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<AdminQuotaRequestItem>(
          `/quota-requests/${encodeURIComponent(item.request_id)}/reject`,
          { method: "POST", body: trimmed ? { note: trimmed } : {} },
        ),
      { successMessage: "提额申请已拒绝", onSuccess: () => onRejected() },
    );
    if (outcome.kind === "session_expired") {
      onOpenChange(false);
      return;
    }
    if (outcome.kind === "error" && outcome.error.param === "note") {
      setFieldError(outcome.error.message);
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={(open) => {
        if (!submitting) onOpenChange(open);
      }}
      title="拒绝提额申请"
      description={`拒绝 ${item.email} 期望额度 ${formatPt(item.requested_pt_micro)} pt 的申请；成员的原个人额度保持不变。`}
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button variant="danger" isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="提交中" />
                提交中…
              </>
            ) : (
              "确认拒绝"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <FormField
            label="备注（可选）"
            name="quota-request-reject-note"
            multiline
            placeholder="说明拒绝原因，例如：可先使用不扣预算模型"
            value={note}
            onValueChange={(next) => {
              setNote(next);
              setFieldError(null);
              action.clearError();
            }}
            error={fieldError}
            isDisabled={submitting}
          />
          <p
            data-testid="reject-note-count"
            className={noteLength > 500 ? "text-xs text-danger" : "text-xs text-muted"}
          >
            {`${noteLength} / 500`}
          </p>
        </div>
        {error && !fieldError ? (
          <ErrorAlert message={error.message} requestId={error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}
