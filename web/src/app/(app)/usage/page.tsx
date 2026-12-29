import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { PageFailureView } from "@/components/console";
import { requireSession } from "@/lib/session";
import { firstFailure, loadProjectContext, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { buildUsageQuery } from "@/lib/consoleModel";
import { resolveUsageRange } from "@/lib/rangeParams";
import { UsageManager } from "./UsageManager";
import type {
  APIKeyListResp,
  ModelListResp,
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

  const contextRes = await loadProjectContext(param(params, "project"));
  if (!contextRes.ok) return <PageFailureView failure={contextRes} />;
  const { projectId, project } = contextRes.data;

  const range = resolveUsageRange(param(params, "range"), param(params, "from"), param(params, "to"));
  const granularity = param(params, "granularity") === "hour" ? "hour" : "day";
  const keyFilter = param(params, "key");
  const modelFilter = param(params, "model");

  const filters = {
    granularity,
    project: projectId ?? "",
    key: keyFilter,
    model: modelFilter,
    from: range.from,
    to: range.to,
  };

  const usagePath = `/usage?${buildUsageQuery({ ...filters, dimension: "model" })}`;
  // The summary endpoint powers the error-rate KPI for preset ranges only
  // (it accepts range=24h|7d|30d|90d, no filters). Fetch it when the range is
  // a preset and no key/model filter narrows the bucket totals.
  const summaryRange =
    range.range !== "custom" && !keyFilter && !modelFilter ? range.range : null;
  const summaryPath = summaryRange ? `/usage/summary?range=${summaryRange}` : null;

  const [usageRes, summaryRes, keysRes, modelsRes] = await Promise.all([
    pageFetch<UsageResp>(usagePath),
    summaryPath ? pageFetch<UsageSummaryResp>(summaryPath) : Promise.resolve(null),
    projectId
      ? pageFetch<APIKeyListResp>(`/projects/${encodeURIComponent(projectId)}/keys?limit=100`)
      : Promise.resolve(null),
    pageFetch<ModelListResp>("/models?limit=100"),
  ]);

  const failure = firstFailure([usageRes]);
  if (failure && failure.kind === "forbidden") {
    return <PageFailureView failure={failure} />;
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
        range={range.range}
        customFrom={range.range === "custom" ? range.from : ""}
        customTo={range.range === "custom" ? range.to : ""}
        granularity={granularity}
        keyFilter={keyFilter}
        modelFilter={modelFilter}
        from={range.from}
        to={range.to}
        usage={usageRes.ok ? usageRes.data : null}
        usageError={usageRes.ok ? null : { message: usageRes.message, requestId: usageRes.requestId }}
        errorRate={summary ? summary.error_rate : null}
      />
    </PageContainer>
  );
}
