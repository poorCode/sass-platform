import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { normaliseProjectList, resolveProjectId } from "@/lib/sessionModel";
import { isForbiddenFailure, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT } from "@/lib/consoleModel";
import { activeCursor, parseCursorTrail } from "@/lib/cursorPagination";
import { getRouteById } from "@/lib/routes";
import { KeysManager } from "./KeysManager";
import type { APIKeyListResp, ProjectListResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("keys")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

const KEY_LIMIT = CONSOLE_LIST_LIMIT;

/**
 * `/keys` — API Key 管理 (console-ia §5.2): current project hint, search +
 * status filter, cursor-paginated key table, create (one-time plaintext
 * modal + forced「我已保存」), rotate, rename, disable/enable, revoke (confirm)
 * and key events, with RBAC-gated actions. The project context comes from
 * `?project=` (default: earliest active project, console-ia §3).
 */
export default async function KeysPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  const session = await requireSession();
  const role = session.role;

  const projectsRes = await pageFetch<ProjectListResp>("/projects?limit=100");
  if (!projectsRes.ok) {
    if (isForbiddenFailure(projectsRes)) {
      return (
        <PageContainer width="wide">
          <ForbiddenCard message={projectsRes.message} requestId={projectsRes.requestId} />
        </PageContainer>
      );
    }
    return (
      <PageContainer width="wide">
        <ConsoleErrorCard message={projectsRes.message} requestId={projectsRes.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }
  const projects = normaliseProjectList(projectsRes.data);
  const projectId = resolveProjectId(projects, param(params, "project"));
  const project = projects.find((p) => p.id === projectId);

  if (!projectId || !project) {
    return (
      <PageContainer width="wide">
        <KeysManager
          role={role}
          project={null}
          initialStatus=""
          initialQ=""
          cursorTrail={[]}
          nextCursor={null}
          keys={[]}
          error={null}
        />
      </PageContainer>
    );
  }

  const status = param(params, "status");
  const q = param(params, "q");
  const cursorTrail = parseCursorTrail(param(params, "cursor"));
  const validStatus = ["active", "disabled", "revoked"].includes(status) ? status : "";
  const query = buildQueryString({ limit: KEY_LIMIT, cursor: activeCursor(cursorTrail) });
  const keysRes = await pageFetch<APIKeyListResp>(
    `/projects/${encodeURIComponent(projectId)}/keys${query ? `?${query}` : ""}`,
  );
  if (!keysRes.ok && isForbiddenFailure(keysRes)) {
    return (
      <PageContainer width="wide">
        <ForbiddenCard message={keysRes.message} requestId={keysRes.requestId} />
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      <KeysManager
        role={role}
        project={{ id: project.id, name: project.name, status: project.status }}
        initialStatus={validStatus}
        initialQ={q}
        cursorTrail={cursorTrail}
        nextCursor={keysRes.ok ? keysRes.data.next_cursor : null}
        keys={keysRes.ok ? keysRes.data.items : []}
        error={keysRes.ok ? null : { message: keysRes.message, requestId: keysRes.requestId }}
      />
    </PageContainer>
  );
}
