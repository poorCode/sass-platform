import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { PersonalKeyCard } from "./PersonalKeyCard";
import { PersonalQuotaCard } from "./PersonalQuotaCard";
import { PersonalQuotaRequestCard } from "./PersonalQuotaRequestCard";
import { PersonalQuotaRulesCard } from "./PersonalQuotaRulesCard";
import { param, type SearchParams } from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { CONSOLE_LIST_LIMIT } from "@/lib/consoleModel";
import type {
  PersonalAPIKeyResp,
  PersonalQuotaResp,
  QuotaRequestListResp,
} from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("personal")?.title,
};

// Request-time page: session cookie is read on every request, so navigation
// blocks. A layout's `instant = false` does not cover child pages; opt this
// segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/personal` — 个人额度 (console-ia §5.9): the session user's own Personal
 * Quota surface (all active roles, own data only). Composes the 个人额度 card
 * and 额度规则 card (`GET /personal/quota`), the 提额申请 card (submit → pending
 * → cancel → 「我的申请」 history; `GET/POST /personal/quota-requests`,
 * `POST /personal/quota-requests/:id/cancel`) and the 「我的 API Key」card
 * (generate → one-time plaintext → forced confirmation; masked display;
 * rotate with confirm → new plaintext); later tickets add the KPI row,
 * charts and model breakdown onto the same page.
 */
export default async function PersonalPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  const requestsCursor = param(params, "rcursor");
  await requireSession();
  const requestsQuery = buildQueryString({ limit: CONSOLE_LIST_LIMIT, cursor: requestsCursor });
  const [quotaRes, keyRes, requestsRes] = await Promise.all([
    pageFetch<PersonalQuotaResp>("/personal/quota"),
    pageFetch<PersonalAPIKeyResp>("/personal/api-key"),
    pageFetch<QuotaRequestListResp>(`/personal/quota-requests${requestsQuery ? `?${requestsQuery}` : ""}`),
  ]);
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
        <PersonalQuotaRequestCard
          requests={requestsRes.data.items}
          nextCursor={requestsRes.data.next_cursor}
          hasPrev={requestsCursor !== ""}
          loadMoreHref={(cursor) => {
            const query = buildQueryString({ rcursor: cursor });
            return query ? `/personal?${query}` : "/personal";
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
