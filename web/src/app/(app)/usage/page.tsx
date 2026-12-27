import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { normaliseProjectList, resolveProjectId } from "@/lib/sessionModel";
import { isForbiddenFailure, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import {
  buildUsageQuery,
  parseUsageRange,
  usageRangeToFromTo,
} from "@/lib/consoleModel";
import { UsageManager } from "./UsageManager";
import type {
  APIKeyListResp,
  ModelListResp,
  ProjectListResp,
  UsageResp,
  UsageSummaryResp,
} from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("usage")?.title,
};

// Request-time page (session cookie + URL query): opted out of instant
// navigation validation. A layout's `instant = false` does not cover child
// pages (Next.js 16 cacheComponents semantics).
export const instant = false;

/**
 * `/usage` — 用量查询 (console-ia §5.3): filters (time range presets
 * 24h/7d/30d/90d/custom ≤366d, hour/day granularity, Key, Model; project from
 * the header selector `?project=`), KPI row (requests, input/output/cache
 * tokens, error rate), multi-line trend chart, model ranking
 * (HorizontalBarChart), detail table and an async CSV export (progress +
 * download). All filters live in the URL query and drive server fetching.
 */
export default async function UsagePage({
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

  const parsedRange = parseUsageRange(
    param(params, "range"),
    param(params, "from"),
    param(params, "to"),
  );
  const granularity = param(params, "granularity") === "hour" ? "hour" : "day";
  const keyFilter = param(params, "key");
  const modelFilter = param(params, "model");
  const now = new Date();
  const bounds =
    parsedRange.range === "custom"
      ? { from: parsedRange.from ?? "", to: parsedRange.to ?? "" }
      : usageRangeToFromTo(parsedRange.range, now);

  const filters = {
    granularity,
    project: projectId ?? "",
    key: keyFilter,
    model: modelFilter,
    from: bounds.from,
    to: bounds.to,
  };

  const usagePath = `/usage?${buildUsageQuery({ ...filters, dimension: "model" })}`;
  // The summary endpoint powers the error-rate KPI for preset ranges only
  // (it accepts range=24h|7d|30d|90d, no filters). Fetch it when the range is
  // a preset and no key/model filter narrows the bucket totals.
  const summaryRange =
    parsedRange.range !== "custom" && !keyFilter && !modelFilter ? parsedRange.range : null;
  const summaryPath = summaryRange ? `/usage/summary?range=${summaryRange}` : null;

  const [usageRes, summaryRes, keysRes, modelsRes] = await Promise.all([
    pageFetch<UsageResp>(usagePath),
    summaryPath ? pageFetch<UsageSummaryResp>(summaryPath) : Promise.resolve(null),
    projectId
      ? pageFetch<APIKeyListResp>(`/projects/${encodeURIComponent(projectId)}/keys?limit=100`)
      : Promise.resolve(null),
    pageFetch<ModelListResp>("/models?limit=100"),
  ]);

  if (!usageRes.ok && isForbiddenFailure(usageRes)) {
    return (
      <PageContainer width="wide">
        <ForbiddenCard message={usageRes.message} requestId={usageRes.requestId} />
      </PageContainer>
    );
  }

  const keys = keysRes && keysRes.ok ? keysRes.data.items : [];
  const models = modelsRes.ok ? modelsRes.data.items : [];
  const summary = summaryRes && summaryRes.ok ? summaryRes.data : null;

  return (
    <PageContainer width="wide">
      <UsageManager
        project={project ? { id: project.id, name: project.name } : null}
        keys={keys.map((k) => ({ id: k.id, name: k.name, status: k.status }))}
        models={models.map((m) => ({ id: m.model_name, name: m.model_name, status: m.status }))}
        range={parsedRange.range}
        customFrom={parsedRange.range === "custom" ? (parsedRange.from ?? "") : ""}
        customTo={parsedRange.range === "custom" ? (parsedRange.to ?? "") : ""}
        granularity={granularity}
        keyFilter={keyFilter}
        modelFilter={modelFilter}
        from={bounds.from}
        to={bounds.to}
        usage={usageRes.ok ? usageRes.data : null}
        usageError={usageRes.ok ? null : { message: usageRes.message, requestId: usageRes.requestId }}
        errorRate={summary ? summary.error_rate : null}
      />
    </PageContainer>
  );
}
