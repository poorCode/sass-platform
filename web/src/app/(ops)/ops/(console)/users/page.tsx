import type { Metadata } from "next";
import Link from "next/link";
import { Card, Table } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { OpsStatusChip } from "@/components/ops";
import { ApiError } from "@/lib/errors";
import { formatRole, formatTime } from "@/lib/format";
import {
  userStatusLabel,
  userStatusTone,
  type OpsUserItem,
} from "@/lib/opsModel";
import { opsPageFetch } from "@/lib/opsSession";
import { UserSearchForm } from "./UserSearchForm";
import { UserActions } from "./UserActions";

export const metadata: Metadata = {
  title: "用户",
};

// Request-time page: ops session cookie and URL query are read on every
// request, so navigation blocks. A layout's `instant = false` does not cover
// child pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

type UsersPageProps = {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
};

type SearchOutcome =
  | { kind: "found"; user: OpsUserItem }
  | { kind: "not_found" }
  | { kind: "error"; message: string; requestId: string | null };

async function searchUser(email: string): Promise<SearchOutcome> {
  try {
    const user = await opsPageFetch<OpsUserItem>(
      `/users?email=${encodeURIComponent(email)}`,
    );
    return { kind: "found", user };
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) {
      return { kind: "not_found" };
    }
    if (error instanceof ApiError && error.status === 400) {
      return { kind: "error", message: error.message, requestId: error.requestId };
    }
    throw error;
  }
}

/**
 * `/ops/users` (ops-console §5): exact email search (required) → user info
 * card (status, last_login_at, orgs) with disable/enable/generate password
 * reset link actions (confirm dialogs; one-time reset link + token display).
 */
export default async function OpsUsersPage({ searchParams }: UsersPageProps) {
  const params = await searchParams;
  const rawEmail = Array.isArray(params.email) ? params.email[0] : params.email;
  const email = (rawEmail ?? "").trim();

  const outcome: SearchOutcome | null = email ? await searchUser(email) : null;

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">用户</h1>
        <p className="mt-1 text-sm text-muted">
          按邮箱精确查找租户用户，停用 / 启用账号或生成一次性密码重置链接。
        </p>
      </div>

      <UserSearchForm key={email} email={email} />

      {outcome === null ? (
        <TitledCard title="用户信息">
          <Card.Content>
            <EmptyState
              title="输入完整邮箱进行精确搜索"
              description="搜索邮箱区分大小写不敏感，需填写完整邮箱地址（如 user@example.com）。"
            />
          </Card.Content>
        </TitledCard>
      ) : outcome.kind === "not_found" ? (
        <TitledCard title="用户信息">
          <Card.Content>
            <EmptyState
              title="未找到该邮箱对应的用户"
              description={`没有找到邮箱为 ${email} 的租户用户，请确认邮箱地址后重试。`}
            />
          </Card.Content>
        </TitledCard>
      ) : outcome.kind === "error" ? (
        <TitledCard title="用户信息">
          <Card.Content>
            <div role="alert" className="rounded-xl border border-danger/30 bg-danger/5 p-3 text-sm text-danger">
              {outcome.message}
              {outcome.requestId ? (
                <span className="ml-2 font-mono text-xs">request_id: {outcome.requestId}</span>
              ) : null}
            </div>
          </Card.Content>
        </TitledCard>
      ) : (
        <UserResultCard user={outcome.user} />
      )}
    </div>
  );
}

function UserResultCard({ user }: { user: OpsUserItem }) {
  return (
    <div className="flex flex-col gap-4">
      <Card role="group" aria-label="用户信息">
        <Card.Header className="flex flex-wrap items-center justify-between gap-2">
          <Card.Title className="text-base">用户信息</Card.Title>
          <OpsStatusChip label={userStatusLabel(user.status)} tone={userStatusTone(user.status)} />
        </Card.Header>
        <Card.Content className="flex flex-col gap-4">
          <dl className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-3">
            <div className="flex flex-col gap-0.5">
              <dt className="text-xs font-medium text-muted">邮箱</dt>
              <dd className="break-all text-sm font-medium text-foreground">{user.email}</dd>
            </div>
            <div className="flex flex-col gap-0.5">
              <dt className="text-xs font-medium text-muted">用户 ID</dt>
              <dd className="break-all font-mono text-xs text-foreground">{user.user_id}</dd>
            </div>
            <div className="flex flex-col gap-0.5">
              <dt className="text-xs font-medium text-muted">状态</dt>
              <dd className="text-sm text-foreground">{userStatusLabel(user.status)}</dd>
            </div>
            <div className="flex flex-col gap-0.5">
              <dt className="text-xs font-medium text-muted">最近登录时间（last_login_at）</dt>
              <dd className="text-sm text-foreground">
                {user.last_login_at ? formatTime(user.last_login_at) : "从未登录"}
              </dd>
            </div>
          </dl>
          <div className="flex flex-col gap-2">
            <span className="text-xs font-medium text-muted">所属 Organization</span>
            {user.orgs.length === 0 ? (
              <p className="text-sm text-muted">该用户不属于任何 Organization。</p>
            ) : (
              <Table>
                <Table.ScrollContainer>
                  <Table.Content aria-label="所属 Organization" className="min-w-[520px]">
                    <Table.Header>
                      <Table.Column isRowHeader>Organization</Table.Column>
                      <Table.Column>角色</Table.Column>
                      <Table.Column>成员状态</Table.Column>
                      <Table.Column>Organization 状态</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {user.orgs.map((org) => (
                        <Table.Row key={org.org_id} id={org.org_id}>
                          <Table.Cell>
                            <Link
                              href={`/ops/orgs/${encodeURIComponent(org.org_id)}`}
                              className="font-medium text-accent underline-offset-4 hover:underline"
                            >
                              {org.org_name}
                            </Link>
                            <div className="text-xs text-muted">{org.org_id}</div>
                          </Table.Cell>
                          <Table.Cell>{formatRole(org.role)}</Table.Cell>
                          <Table.Cell>{org.status}</Table.Cell>
                          <Table.Cell>{org.status === "active" ? "正常" : org.status}</Table.Cell>
                        </Table.Row>
                      ))}
                    </Table.Body>
                  </Table.Content>
                </Table.ScrollContainer>
              </Table>
            )}
          </div>
        </Card.Content>
      </Card>
      <UserActions key={user.user_id} user={user} />
    </div>
  );
}
