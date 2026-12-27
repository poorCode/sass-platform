import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { PersonalKeyCard } from "./PersonalKeyCard";
import type { PersonalAPIKeyResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("personal")?.title,
};

// Request-time page: session cookie is read on every request, so navigation
// blocks. A layout's `instant = false` does not cover child pages; opt this
// segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/personal` — 个人额度 (console-ia §5.9): the session user's own Personal
 * Quota surface (all active roles, own data only). This ticket renders the
 * 「我的 API Key」card (generate → one-time plaintext → forced confirmation;
 * masked display; rotate with confirm → new plaintext); later tickets compose
 * the quota card, KPI, charts, model breakdown, rules card and quota requests
 * onto the same page.
 */
export default async function PersonalPage() {
  await requireSession();
  const keyRes = await pageFetch<PersonalAPIKeyResp>("/personal/api-key");
  if (!keyRes.ok) {
    if (isForbiddenFailure(keyRes)) {
      return (
        <PageContainer width="wide">
          <ForbiddenCard message={keyRes.message} requestId={keyRes.requestId} />
        </PageContainer>
      );
    }
    return (
      <PageContainer width="wide">
        <ConsoleErrorCard message={keyRes.message} requestId={keyRes.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="wide">
      <div className="flex flex-col gap-4" data-testid="personal-page">
        <PersonalKeyCard
          initialKey={keyRes.data.key}
          hasActiveProject={keyRes.data.has_active_project}
        />
      </div>
    </PageContainer>
  );
}
