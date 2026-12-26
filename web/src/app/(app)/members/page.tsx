import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import { isForbiddenFailure, pageFetch } from "@/lib/consoleServer";
import { getRouteById } from "@/lib/routes";
import { MembersManager } from "./MembersManager";
import type {
  InvitationListResp,
  MemberListResp,
  OrgItem,
} from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("members")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/members` — 成员与组织 (console-ia §5.6): members table (role Select,
 * remove with the current password, last_login_at only for Owner/Admin),
 * invitations table (create → one-time invite link + token, resend, revoke),
 * Organization rename, org switcher and leave-org (confirm). Member /
 * invitation / org management is Owner/Admin; Owner-role changes are
 * Owner-only (`lib/consoleModel` RBAC helpers).
 */
export default async function MembersPage() {
  const session = await requireSession();
  const [orgRes, membersRes, invitationsRes] = await Promise.all([
    pageFetch<OrgItem>("/org"),
    pageFetch<MemberListResp>("/members?limit=100"),
    pageFetch<InvitationListResp>("/invitations?limit=100"),
  ]);

  const firstFailure = [orgRes, membersRes, invitationsRes].find((r) => !r.ok);
  if (firstFailure && !firstFailure.ok) {
    if (isForbiddenFailure(firstFailure)) {
      return (
        <PageContainer width="narrow">
          <ForbiddenCard message={firstFailure.message} requestId={firstFailure.requestId} />
        </PageContainer>
      );
    }
    return (
      <PageContainer width="narrow">
        <ConsoleErrorCard message={firstFailure.message} requestId={firstFailure.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }

  return (
    <PageContainer width="narrow">
      <MembersManager
        session={session}
        org={orgRes.ok ? orgRes.data : null}
        members={membersRes.ok ? membersRes.data.items : []}
        invitations={invitationsRes.ok ? invitationsRes.data.items : []}
      />
    </PageContainer>
  );
}
