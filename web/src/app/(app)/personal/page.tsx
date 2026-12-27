import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT } from "@/lib/consoleModel";
import { getRouteById } from "@/lib/routes";
import { activeCursor, parseCursorTrail } from "@/lib/cursorPagination";
import {
  buildPersonalUsageApiPath,
  parsePersonalGranularity,
  parsePersonalUsageRange,
  personalRangeBounds,
} from "@/lib/personalUsageModel";
import { PersonalKeyCard } from "./PersonalKeyCard";
import { PersonalQuotaCard } from "./PersonalQuotaCard";
import { PersonalQuotaRequestCard } from "./PersonalQuotaRequestCard";
import { PersonalQuotaRulesCard } from "./PersonalQuotaRulesCard";
import { PersonalUsageSection } from "./PersonalUsageSection";
import type {
  PersonalAPIKeyResp,
  PersonalQuotaResp,
  PersonalUsageResp,
  QuotaRequestListResp,
} from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("personal")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/personal` — 个人额度 (console-ia §5.9): the session user's own Personal
 * Quota surface (all active roles, own data only). Composes the 个人额度 card
 * + 额度规则 card (`GET /personal/quota`), the 本月 KPI + 用量与花费 section
 * (`GET /personal/usage`: range presets 今天/近 7 天/近 14 天/近 30 天/自定义
 * ≤ 30 days, 花费/Tokens charts with 总量/按模型 toggles, 按模型细分 table,
 * `?model=` single-model trend), the 提额申请 card (submit → pending → cancel
 * → 「我的申请」 history; `GET/POST /personal/quota-requests`,
 * `POST /personal/quota-requests/:id/cancel`) and the 「我的 API Key」card.
 * Range, granularity, model (`?range=&from=&to=&granularity=&model=`) and the
 * quota-request cursor (`?rcursor=`) live in the URL query and drive server
 * fetching.
 */
export default async function PersonalPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  const requestsTrail = parseCursorTrail(param(params, "rcursor"));
  await requireSession();

  const now = new Date();
  const parsedRange = parsePersonalUsageRange(
    param(params, "range"),
    param(params, "from"),
    param(params, "to"),
    now,
  );
  const modelFilter = param(params, "model");
  // A `?model=` deep link is the single-model daily trend, so it defaults to
  // day granularity even when the range is the default「今天」; an explicit
  // `granularity=` always wins.
  const rawGranularity = param(params, "granularity") || (modelFilter ? "day" : "");
  const granularity = parsePersonalGranularity(rawGranularity, parsedRange.range);
  const bounds =
    parsedRange.range === "custom"
      ? { from: parsedRange.from ?? "", to: parsedRange.to ?? "" }
      : personalRangeBounds(parsedRange.range, now);
  const usagePath = buildPersonalUsageApiPath({
    granularity,
    from: bounds.from,
    to: bounds.to,
    model: modelFilter,
  });
  const requestsQuery = buildQueryString({
    limit: CONSOLE_LIST_LIMIT,
    cursor: activeCursor(requestsTrail),
  });

  const [quotaRes, keyRes, usageRes, requestsRes] = await Promise.all([
    pageFetch<PersonalQuotaResp>("/personal/quota"),
    pageFetch<PersonalAPIKeyResp>("/personal/api-key"),
    pageFetch<PersonalUsageResp>(usagePath),
    pageFetch<QuotaRequestListResp>(
      `/personal/quota-requests${requestsQuery ? `?${requestsQuery}` : ""}`,
    ),
  ]);
  // Quota/key/quota-request failures break the page; a usage failure renders
  // inline in the usage section.
  const firstFailure = [quotaRes, keyRes, requestsRes].find((r) => !r.ok);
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
  if (!quotaRes.ok || !keyRes.ok || !requestsRes.ok) {
    // Unreachable: the first-failure check above returns for any non-ok
    // result; this guard only narrows the union for TypeScript.
    return null;
  }

  return (
    <PageContainer width="wide">
      <div className="flex flex-col gap-4" data-testid="personal-page">
        <PersonalQuotaCard quota={quotaRes.data} />
        <PersonalUsageSection
          quota={quotaRes.data}
          usage={usageRes.ok ? usageRes.data : null}
          usageError={
            usageRes.ok ? null : { message: usageRes.message, requestId: usageRes.requestId }
          }
          range={parsedRange.range}
          customFrom={parsedRange.range === "custom" ? (parsedRange.from ?? "") : ""}
          customTo={parsedRange.range === "custom" ? (parsedRange.to ?? "") : ""}
          granularity={granularity}
          granularityExplicit={param(params, "granularity") !== ""}
          modelFilter={modelFilter}
          from={bounds.from}
          to={bounds.to}
        />
        <PersonalQuotaRequestCard
          requests={requestsRes.data.items}
          nextCursor={requestsRes.data.next_cursor}
          cursorTrail={requestsTrail}
          pageQuery={{
            range: parsedRange.range,
            granularity,
            from: parsedRange.range === "custom" ? (parsedRange.from ?? "") : "",
            to: parsedRange.range === "custom" ? (parsedRange.to ?? "") : "",
            model: modelFilter,
          }}
        />
        <PersonalQuotaRulesCard quota={quotaRes.data} />
        <PersonalKeyCard
          initialKey={keyRes.data.key}
          hasActiveProject={keyRes.data.has_active_project}
        />
      </div>
    </PageContainer>
  );
}
