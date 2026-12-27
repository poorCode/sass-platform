import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { normaliseProjectList, resolveProjectId } from "@/lib/sessionModel";
import { isForbiddenFailure, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT, logsRangeBounds, parseLogsRange } from "@/lib/consoleModel";
import { activeCursor, parseCursorTrail } from "@/lib/cursorPagination";
import { LogsManager, type DetailState } from "./LogsManager";
import type {
  APIKeyListResp,
  CallRecordDetailResp,
  CallRecordListResp,
  ModelListResp,
  ProjectListResp,
} from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("logs")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

const LOG_LIMIT = CONSOLE_LIST_LIMIT;
const STATUS_CLASSES = ["2xx", "4xx", "5xx"];

/**
 * `/logs` — 调用记录 (console-ia §5.4): filter bar (key, model, status class,
 * error_code, request_id search, time range), cursor-paginated table and a
 * `?request_id=` deep-link detail drawer (desktop right Sheet, mobile
 * full-screen) with error-code explanation, latency/TTFT, token snapshot,
 * metered/usage_note, upstream error summary, UsageEvent locator and copy
 * troubleshooting info. An unknown request_id renders a not-found empty state
 * inside the drawer.
 */
export default async function LogsPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  await requireSession();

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

  const keyFilter = param(params, "key");
  const modelFilter = param(params, "model");
  const rawStatus = param(params, "status");
  const status = STATUS_CLASSES.includes(rawStatus) ? rawStatus : "";
  const errorCode = param(params, "error_code");
  const requestIdFilter = param(params, "request_id_filter");
  const parsedRange = parseLogsRange(param(params, "range"), param(params, "from"), param(params, "to"));
  const { from, to } = logsRangeBounds(parsedRange);
  const cursorTrail = parseCursorTrail(param(params, "cursor"));
  const sort = param(params, "sort");
  const detailRequestId = param(params, "request_id");

  const listQuery = buildQueryString({
    project: projectId ?? "",
    key: keyFilter,
    model: modelFilter,
    status,
    error_code: errorCode,
    request_id: requestIdFilter,
    from,
    to,
    sort,
    limit: LOG_LIMIT,
    cursor: activeCursor(cursorTrail),
  });

  const [recordsRes, keysRes, modelsRes, detailRes] = await Promise.all([
    pageFetch<CallRecordListResp>(`/call-records${listQuery ? `?${listQuery}` : ""}`),
    projectId
      ? pageFetch<APIKeyListResp>(`/projects/${encodeURIComponent(projectId)}/keys?limit=100`)
      : Promise.resolve(null),
    pageFetch<ModelListResp>("/models?limit=100"),
    detailRequestId
      ? pageFetch<CallRecordDetailResp>(`/call-records/${encodeURIComponent(detailRequestId)}`)
      : Promise.resolve(null),
  ]);

  if (!recordsRes.ok && isForbiddenFailure(recordsRes)) {
    return (
      <PageContainer width="wide">
        <ForbiddenCard message={recordsRes.message} requestId={recordsRes.requestId} />
      </PageContainer>
    );
  }

  const keys = keysRes && keysRes.ok ? keysRes.data.items : [];
  const models = modelsRes.ok ? modelsRes.data.items : [];

  let detail: DetailState | null = null;
  if (detailRes !== null) {
    if (detailRes.ok) {
      detail = { kind: "found", data: detailRes.data };
    } else if (detailRes.kind === "forbidden") {
      detail = { kind: "error", message: detailRes.message, requestId: detailRes.requestId };
    } else if (detailRes.status === 404) {
      detail = { kind: "not_found" };
    } else {
      detail = { kind: "error", message: detailRes.message, requestId: detailRes.requestId };
    }
  }

  return (
    <PageContainer width="wide">
      <LogsManager
        project={project ? { id: project.id, name: project.name } : null}
        keys={keys.map((k) => ({ id: k.id, name: k.name, status: k.status }))}
        models={models.map((m) => ({ id: m.model_name, name: m.model_name, status: m.status }))}
        keyFilter={keyFilter}
        modelFilter={modelFilter}
        status={status}
        errorCode={errorCode}
        requestIdFilter={requestIdFilter}
        range={parsedRange.range}
        from={from}
        to={to}
        sort={sort}
        cursorTrail={cursorTrail}
        records={recordsRes.ok ? recordsRes.data.items : []}
        nextCursor={recordsRes.ok ? recordsRes.data.next_cursor : null}
        listError={recordsRes.ok ? null : { message: recordsRes.message, requestId: recordsRes.requestId }}
        detailRequestId={detailRequestId}
        detail={detail}
      />
    </PageContainer>
  );
}
