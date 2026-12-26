import type { Metadata } from "next";
import Link from "next/link";
import { Card, Table } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { OpsStatusChip } from "@/components/ops";
import { formatTime } from "@/lib/format";
import {
  orgStatusLabel,
  orgStatusTone,
  type OpsOrgListResponse,
} from "@/lib/opsModel";
import { opsPageFetch } from "@/lib/opsSession";
import { buildQueryString } from "@/lib/query";
import { CreateOrgButton } from "./CreateOrgButton";
import { OrgsFilterForm } from "./OrgsFilterForm";

export const metadata: Metadata = {
  title: "Organization",
};

// Request-time page: ops session cookie and URL query are read on every
// request, so navigation blocks. A layout's `instant = false` does not cover
// child pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

type OrgsPageProps = {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
};

function first(value: string | string[] | undefined): string {
  if (Array.isArray(value)) return value[0] ?? "";
  return value ?? "";
}

const ORG_STATUSES = ["active", "suspended"] as const;
const PAGE_LIMIT = 20;

/**
 * `/ops/orgs` (ops-console §5): Organization table (name, status, member and
 * project counts, created time) with status filter/search, cursor pagination
 * and the "开通 Organization" dialog (one-time invite link + token).
 */
export default async function OpsOrgsPage({ searchParams }: OrgsPageProps) {
  const params = await searchParams;
  const rawStatus = first(params.status);
  const status = ORG_STATUSES.includes(rawStatus as (typeof ORG_STATUSES)[number])
    ? rawStatus
    : "";
  const q = first(params.q);
  const cursor = first(params.cursor);

  const query = buildQueryString({ status, q: q.trim(), limit: PAGE_LIMIT, cursor });
  const data = await opsPageFetch<OpsOrgListResponse>(`/orgs?${query}`);
  const filterQuery = buildQueryString({ status, q: q.trim() });
  const nextHref = data.next_cursor
    ? `/ops/orgs?${buildQueryString({ status, q: q.trim(), cursor: data.next_cursor })}`
    : null;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
            Organization
          </h1>
          <p className="mt-1 text-sm text-muted">
            开通 Organization（生成首任 Owner 邀请链接）以及挂起 / 恢复管理。
          </p>
        </div>
        <CreateOrgButton />
      </div>

      <OrgsFilterForm key={`${status}:${q}`} status={status} q={q} />

      <TitledCard title={`Organization 列表${data.items.length > 0 ? `（${data.items.length}）` : ""}`}>
        {data.items.length === 0 ? (
          <Card.Content>
            <EmptyState
              title="没有找到 Organization"
              description={
                q.trim() || status
                  ? "没有符合当前筛选条件的 Organization，请调整状态筛选或搜索关键词。"
                  : "还没有 Organization，点击「开通 Organization」创建第一个。"
              }
            />
          </Card.Content>
        ) : (
          <Card.Content className="px-0 pb-0">
            <Table>
              <Table.ScrollContainer>
                <Table.Content aria-label="Organization 列表" className="min-w-[820px]">
                  <Table.Header>
                    <Table.Column isRowHeader>名称</Table.Column>
                    <Table.Column>状态</Table.Column>
                    <Table.Column>成员数</Table.Column>
                    <Table.Column>项目数</Table.Column>
                    <Table.Column>创建时间</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {data.items.map((org) => (
                      <Table.Row key={org.id} id={org.id}>
                        <Table.Cell>
                          <Link
                            href={`/ops/orgs/${encodeURIComponent(org.id)}`}
                            className="font-medium text-accent underline-offset-4 hover:underline"
                          >
                            {org.name}
                          </Link>
                          <div className="text-xs text-muted">{org.id}</div>
                        </Table.Cell>
                        <Table.Cell>
                          <OpsStatusChip
                            label={orgStatusLabel(org.status)}
                            tone={orgStatusTone(org.status)}
                          />
                        </Table.Cell>
                        <Table.Cell>{org.member_count}</Table.Cell>
                        <Table.Cell>{org.project_count}</Table.Cell>
                        <Table.Cell>
                          <span className="text-sm text-muted">{formatTime(org.created_at)}</span>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          </Card.Content>
        )}
      </TitledCard>

      {nextHref || cursor ? (
        <div className="flex items-center justify-between gap-3">
          {cursor ? (
            <Link
              href={`/ops/orgs${filterQuery ? `?${filterQuery}` : ""}`}
              className="text-sm font-medium text-accent underline-offset-4 hover:underline"
            >
              返回第一页
            </Link>
          ) : (
            <span />
          )}
          {nextHref ? (
            <Link
              href={nextHref}
              className="inline-flex h-9 items-center rounded-xl border border-separator bg-surface px-3 text-sm font-medium text-foreground outline-none hover:bg-default focus-visible:ring-2 focus-visible:ring-focus"
            >
              下一页
            </Link>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}
