import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { PageFailureView } from "@/components/console";
import { requireSession } from "@/lib/session";
import { loadProjectContext, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT } from "@/lib/consoleModel";
import { readCursor } from "@/lib/cursorPagination";
import { getRouteById } from "@/lib/routes";
import { KeysManager } from "./KeysManager";
import type { APIKeyListResp } from "@/lib/consoleTypes";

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

  const contextRes = await loadProjectContext(param(params, "project"));
  if (!contextRes.ok) return <PageFailureView failure={contextRes} />;
  const { projectId, project } = contextRes.data;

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
  const cursorReq = readCursor(param(params, "cursor"));
  const cursorTrail = cursorReq.trail;
  const validStatus = ["active", "disabled", "revoked"].includes(status) ? status : "";
  const query = buildQueryString({ limit: KEY_LIMIT, cursor: cursorReq.cursor });
  const keysRes = await pageFetch<APIKeyListResp>(
    `/projects/${encodeURIComponent(projectId)}/keys${query ? `?${query}` : ""}`,
  );
  if (!keysRes.ok && keysRes.kind === "forbidden") {
    return <PageFailureView failure={keysRes} />;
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
