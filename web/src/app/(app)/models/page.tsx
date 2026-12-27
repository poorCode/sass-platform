import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { activeCursor, parseCursorTrail } from "@/lib/cursorPagination";
import {
  buildModelsApiQuery,
  parseModelsBudget,
  parseModelsSort,
} from "@/lib/modelsModel";
import { ModelsManager } from "./ModelsManager";
import type { ModelListResp, ModelSummaryResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("models")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/models` — 模型价格 (console-ia §5.7a): KPI cards (可用模型、不扣预算模型、
 * 最高/最低输入价), search capsule (`?q=`), budget filter capsule
 * (`?budget=all|non_budget|budget`), sort toggle (`?sort=name|price`),
 * responsive model cards (USD list price and discounted pt price per
 * component, non-budget marker, context window, max output, modalities) and
 * cursor pagination (`?cursor=`, 20 per page). Any active member can read.
 */
export default async function ModelsPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  await requireSession();

  const q = param(params, "q");
  const sort = parseModelsSort(param(params, "sort"));
  const budget = parseModelsBudget(param(params, "budget"));
  const cursorTrail = parseCursorTrail(param(params, "cursor"));
  const query = buildModelsApiQuery({ q, sort, budget, cursor: activeCursor(cursorTrail) });

  const [summaryRes, modelsRes] = await Promise.all([
    pageFetch<ModelSummaryResp>("/models/summary"),
    pageFetch<ModelListResp>(`/models?${query}`),
  ]);

  const firstFailure = [summaryRes, modelsRes].find((r) => !r.ok);
  if (firstFailure && !firstFailure.ok) {
    if (isForbiddenFailure(firstFailure)) {
      return (
        <PageContainer width="wide">
          <ForbiddenCard message={firstFailure.message} requestId={firstFailure.requestId} />
        </PageContainer>
      );
    }
    return (
      <PageContainer width="wide">
        <ConsoleErrorCard message={firstFailure.message} requestId={firstFailure.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      <ModelsManager
        summary={summaryRes.ok ? summaryRes.data : null}
        models={modelsRes.ok ? modelsRes.data.items : []}
        initialQ={q}
        sort={sort}
        budget={budget}
        cursorTrail={cursorTrail}
        nextCursor={modelsRes.ok ? modelsRes.data.next_cursor : null}
      />
    </PageContainer>
  );
}
