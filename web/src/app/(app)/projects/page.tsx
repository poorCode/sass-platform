import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { ProjectsManager } from "./ProjectsManager";
import type { ProjectListResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("projects")?.title,
};

/**
 * `/projects` — 项目 (console-ia §5.5): project table with status badges
 * (active / 已归档 · 只读), create, rename, archive/unarchive (confirm) and
 * delete (requires the current password, §8). Write actions are Owner/Admin
 * only (`canManageProjects`); Developer/Viewer are read-only.
 */
export default async function ProjectsPage() {
  const session = await requireSession();
  const result = await pageFetch<ProjectListResp>("/projects?limit=100");
  if (!result.ok) {
    if (isForbiddenFailure(result)) {
      return (
        <PageContainer width="narrow">
          <ForbiddenCard message={result.message} requestId={result.requestId} />
        </PageContainer>
      );
    }
    return (
      <PageContainer width="narrow">
        <ConsoleErrorCard message={result.message} requestId={result.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="narrow">
      <ProjectsManager
        role={session.role}
        projects={result.data.items}
        nextCursor={result.data.next_cursor}
      />
    </PageContainer>
  );
}
