import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { PageFailureView } from "@/components/console";
import { requireSession } from "@/lib/session";
import { pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT } from "@/lib/consoleModel";
import { readCursor } from "@/lib/cursorPagination";
import { getRouteById } from "@/lib/routes";
import { ProjectsManager } from "./ProjectsManager";
import type { ProjectListResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("projects")?.title,
};

// Request-time page: session cookie is read on every request, so navigation
// blocks. A layout's `instant = false` does not cover child pages; opt this
// segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/projects` — 项目 (console-ia §5.5): project table with status badges
 * (active / 已归档 · 只读), create, rename, archive/unarchive (confirm) and
 * delete (requires the current password, §8). Write actions are Owner/Admin
 * only (`canManageProjects`); Developer/Viewer are read-only.
 */
export default async function ProjectsPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  const session = await requireSession();
  const q = param(params, "q");
  const cursorReq = readCursor(param(params, "cursor"));
  const cursorTrail = cursorReq.trail;
  const query = buildQueryString({
    limit: CONSOLE_LIST_LIMIT,
    q: q.trim(),
    cursor: cursorReq.cursor,
  });
  const result = await pageFetch<ProjectListResp>(`/projects${query ? `?${query}` : ""}`);
  if (!result.ok) return <PageFailureView failure={result} />;

  return (
    <PageContainer width="wide">
      <ProjectsManager
        role={session.role}
        projects={result.data.items}
        initialQ={q}
        cursorTrail={cursorTrail}
        nextCursor={result.data.next_cursor}
      />
    </PageContainer>
  );
}
