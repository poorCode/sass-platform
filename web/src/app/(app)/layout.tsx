import type { ReactNode } from "react";
import { AppShell } from "@/components/shell/AppShell";
import { SessionProvider } from "@/components/session/SessionProvider";
import { displayUserFromSession, normaliseProjectList, type ProjectSummary } from "@/lib/sessionModel";
import { requireSession, serverApiFetch } from "@/lib/session";
import { resolveSupportConfig } from "@/lib/support";

/**
 * The `(app)` shell reads the session at request time (cookies → console-api
 * `GET /session`), so it blocks navigation and is opted out of instant
 * navigation validation (cacheComponents semantics, see
 * docs/architecture/console-ia.md §4 and ADR-0016).
 */
export const instant = false;

/**
 * `(app)` layout: session guard — 401 from `GET /session` redirects to
 * `/login` — then renders SessionProvider (CSRF token) + AppShell with the
 * real user and Organization (docs/architecture/console-ia.md §3-§4).
 */
export default async function AppLayout({ children }: { children: ReactNode }) {
  const session = await requireSession();

  // Project list for the header selector. A failing or stub projects endpoint
  // must not break the shell: degrade to an empty list.
  let projects: ProjectSummary[] = [];
  try {
    const payload = await serverApiFetch<unknown>("/projects");
    projects = normaliseProjectList(payload);
  } catch {
    projects = [];
  }

  const user = {
    ...displayUserFromSession(session),
    orgName: session.current_org.name,
  };

  // 「需要帮助？」 footer entry (observability.md §7.4): SUPPORT_EMAIL /
  // SUPPORT_LINK come from the Helm web Deployment; hidden when unset.
  const support = resolveSupportConfig();

  return (
    <SessionProvider session={session}>
      <AppShell user={user} projects={projects} support={support}>
        {children}
      </AppShell>
    </SessionProvider>
  );
}
