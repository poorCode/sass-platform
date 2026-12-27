import type { Metadata } from "next";
import Link from "next/link";
import { Card } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { OpsStatusChip } from "@/components/ops";
import { ApiError } from "@/lib/errors";
import { formatTokens } from "@/lib/format";
import {
  orgStatusLabel,
  orgStatusTone,
  type OpsOrgItem,
  type OpsOrgProjectsResponse,
  type OpsQuotaResponse,
} from "@/lib/opsModel";
import { opsPageFetch } from "@/lib/opsSession";
import { buildQueryString } from "@/lib/query";
import {
  activeCursor,
  cursorPaginationState,
  parseCursorTrail,
} from "@/lib/cursorPagination";
import { OrgActionButtons } from "./OrgActionButtons";
import { OrgInfoCard } from "./OrgInfoCard";
import { OrgProjectsCard, type OrgProjectWithQuota } from "./OrgProjectsCard";

export const metadata: Metadata = {
  title: "Organization 详情",
};

// Request-time page: route params, ops session cookie and URL query are read
// on every request, so navigation blocks. A layout's `instant = false` does
// not cover child pages; opt this segment out of instant-navigation validation
// itself.
export const instant = false;

type OrgDetailPageProps = {
  params: Promise<{ id: string }>;
  searchParams: Promise<Record<string, string | string[] | undefined>>;
};

async function loadOrg(id: string): Promise<OpsOrgItem | "not_found"> {
  try {
    return await opsPageFetch<OpsOrgItem>(`/orgs/${encodeURIComponent(id)}`);
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) {
      return "not_found";
    }
    throw error;
  }
}

/**
 * `/ops/orgs/[id]` (ops-console §5): Organization info, suspend/resume with
 * confirmation (suspend explains the impact: blocks login and all API calls),
 * project list with status and quota summary / edit link, and the 4-dimension
 * quota edit form (optimistic `project_version`).
 */
export default async function OpsOrgDetailPage({ params, searchParams }: OrgDetailPageProps) {
  const { id } = await params;
  const query = await searchParams;
  const org = await loadOrg(id);

  if (org === "not_found") {
    return (
      <div className="flex flex-col gap-4">
        <Link
          href="/ops/orgs"
          className="w-fit text-sm font-medium text-accent underline-offset-4 hover:underline"
        >
          ← 返回 Organization 列表
        </Link>
        <TitledCard title="Organization 不存在">
          <Card.Content>
            <EmptyState
              title="未找到该 Organization"
              description="Organization ID 不存在或已被删除，请返回列表重新选择。"
            />
          </Card.Content>
        </TitledCard>
      </div>
    );
  }

  const rawCursor = Array.isArray(query.cursor) ? query.cursor[0] : query.cursor;
  const trail = parseCursorTrail(rawCursor ?? "");
  const projectsQuery = buildQueryString({ limit: 50, cursor: activeCursor(trail) });
  const projects = await opsPageFetch<OpsOrgProjectsResponse>(
    `/orgs/${encodeURIComponent(id)}/projects?${projectsQuery}`,
  );
  const pager = cursorPaginationState(trail, projects.next_cursor);
  const selectedProjectId =
    (Array.isArray(query.project) ? query.project[0] : query.project) ||
    projects.items[0]?.id ||
    "";

  // Fetch each project's effective quota summary (the list is one page of up
  // to 50); a failing quota response degrades to null for that row.
  const projectsWithQuota: OrgProjectWithQuota[] = await Promise.all(
    projects.items.map(async (project) => {
      try {
        const quota = await opsPageFetch<OpsQuotaResponse>(
          `/projects/${encodeURIComponent(project.id)}/quota`,
        );
        return { ...project, quota };
      } catch (error) {
        if (error instanceof ApiError && error.status === 401) {
          throw error;
        }
        return { ...project, quota: null };
      }
    }),
  );

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <Link
          href="/ops/orgs"
          className="w-fit text-sm font-medium text-accent underline-offset-4 hover:underline"
        >
          ← 返回 Organization 列表
        </Link>
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
            {org.name}
          </h1>
          <OpsStatusChip label={orgStatusLabel(org.status)} tone={orgStatusTone(org.status)} />
        </div>
        <p className="text-sm text-muted">
          ID {org.id} · 成员 {formatTokens(org.member_count)} · 项目 {org.project_count}
        </p>
      </div>

      <div className="grid grid-cols-1 gap-4 xl:grid-cols-2">
        <OrgInfoCard key={`${org.id}:${org.status}`} org={org} />
        <OrgActionButtons org={org} />
      </div>

      <OrgProjectsCard
        orgId={org.id}
        projects={projectsWithQuota}
        page={pager.page}
        totalPages={pager.totalPages}
        pageTrails={pager.pageTrails}
        selectedProjectId={selectedProjectId}
      />
    </div>
  );
}
