import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, ForbiddenCard, RetryButton } from "@/components/console";
import { requireSession } from "@/lib/session";
import {
  isForbiddenFailure,
  pageFetch,
  param,
  type PageResult,
  type SearchParams,
} from "@/lib/consoleServer";
import { buildQueryString } from "@/lib/query";
import { activeCursor, parseCursorTrail } from "@/lib/cursorPagination";
import { CONSOLE_LIST_LIMIT, canManagePersonalQuota } from "@/lib/consoleModel";
import { quotaRequestStatusFromQuery } from "@/lib/quotaRequestModel";
import { getRouteById } from "@/lib/routes";
import { MembersManager } from "./MembersManager";
import type {
  AdminQuotaRequestListResp,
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
 * remove with the current password, last_login_at / personal_quota /
 * pending_quota_request only for Owner/Admin), invitations table (create →
 * one-time invite link + token, resend, revoke), 提额申请 section (Owner/Admin
 * only: status filter `?rq_status=` + cursor `?rcursor=`, approve / reject),
 * Organization rename, org switcher and leave-org (confirm). Member /
 * invitation / org management and quota request review are Owner/Admin;
 * Owner-role changes are Owner-only (`lib/consoleModel` RBAC helpers).
 */
export default async function MembersPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  const session = await requireSession();
  const memberQ = param(params, "mq");
  const invitationQ = param(params, "iq");
  const memberCursor = param(params, "mcursor");
  const invitationCursor = param(params, "icursor");
  const requestStatus = quotaRequestStatusFromQuery(param(params, "rq_status"));
  const requestCursor = param(params, "rcursor");
  const memberTrail = parseCursorTrail(memberCursor);
  const invitationTrail = parseCursorTrail(invitationCursor);
  const requestTrail = parseCursorTrail(requestCursor);
  const membersQuery = buildQueryString({
    limit: CONSOLE_LIST_LIMIT,
    q: memberQ.trim(),
    cursor: activeCursor(memberTrail),
  });
  const invitationsQuery = buildQueryString({
    limit: CONSOLE_LIST_LIMIT,
    q: invitationQ.trim(),
    cursor: activeCursor(invitationTrail),
  });
  const requestsQuery = buildQueryString({
    limit: CONSOLE_LIST_LIMIT,
    status: requestStatus,
    cursor: activeCursor(requestTrail),
  });

  // The Owner/Admin quota-request list is only fetched for roles allowed to
  // see the section; Developer/Viewer never hit the endpoint (no 403 card).
  const canReviewRequests = canManagePersonalQuota(session.role);
  const requestsPromise: Promise<PageResult<AdminQuotaRequestListResp>> = canReviewRequests
    ? pageFetch<AdminQuotaRequestListResp>(`/quota-requests${requestsQuery ? `?${requestsQuery}` : ""}`)
    : Promise.resolve({ ok: true, data: { items: [], next_cursor: null } });

  const [orgRes, membersRes, invitationsRes, requestsRes] = await Promise.all([
    pageFetch<OrgItem>("/org"),
    pageFetch<MemberListResp>(`/members${membersQuery ? `?${membersQuery}` : ""}`),
    pageFetch<InvitationListResp>(`/invitations${invitationsQuery ? `?${invitationsQuery}` : ""}`),
    requestsPromise,
  ]);

  const firstFailure = [orgRes, membersRes, invitationsRes, requestsRes].find((r) => !r.ok);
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
      <MembersManager
        session={session}
        org={orgRes.ok ? orgRes.data : null}
        members={membersRes.ok ? membersRes.data.items : []}
        memberQ={memberQ}
        memberCursorTrail={memberTrail}
        memberNextCursor={membersRes.ok ? membersRes.data.next_cursor : null}
        invitations={invitationsRes.ok ? invitationsRes.data.items : []}
        invitationQ={invitationQ}
        invitationCursorTrail={invitationTrail}
        invitationNextCursor={invitationsRes.ok ? invitationsRes.data.next_cursor : null}
        quotaRequests={requestsRes.ok ? requestsRes.data.items : []}
        quotaRequestStatus={requestStatus}
        quotaRequestCursorTrail={requestTrail}
        quotaRequestNextCursor={requestsRes.ok ? requestsRes.data.next_cursor : null}
      />
    </PageContainer>
  );
}
