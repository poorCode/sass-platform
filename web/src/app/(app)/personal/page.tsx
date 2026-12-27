import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { PersonalKeyCard } from "./PersonalKeyCard";
import { PersonalQuotaCard } from "./PersonalQuotaCard";
import { PersonalQuotaRulesCard } from "./PersonalQuotaRulesCard";
import type { PersonalAPIKeyResp, PersonalQuotaResp } from "@/lib/consoleTypes";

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
 * and 额度规则 card (`GET /personal/quota`) with the 「我的 API Key」card
 * (generate → one-time plaintext → forced confirmation; masked display;
 * rotate with confirm → new plaintext); later tickets add the KPI row,
 * charts, model breakdown and quota requests onto the same page.
 */
export default async function PersonalPage() {
  await requireSession();
  const [quotaRes, keyRes] = await Promise.all([
    pageFetch<PersonalQuotaResp>("/personal/quota"),
    pageFetch<PersonalAPIKeyResp>("/personal/api-key"),
  ]);
  const firstFailure = [quotaRes, keyRes].find((r) => !r.ok);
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
  if (!quotaRes.ok || !keyRes.ok) {
    // Unreachable: the first-failure check above returns for any non-ok
    // result; this guard only narrows the union for TypeScript.
    return null;
  }

  return (
    <PageContainer width="wide">
      <div className="flex flex-col gap-4" data-testid="personal-page">
        <PersonalQuotaCard quota={quotaRes.data} />
        <PersonalQuotaRulesCard quota={quotaRes.data} />
        <PersonalKeyCard
          initialKey={keyRes.data.key}
          hasActiveProject={keyRes.data.has_active_project}
        />
      </div>
    </PageContainer>
  );
}
