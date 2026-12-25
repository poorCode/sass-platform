/**
 * Pure helpers over the console session/project payloads
 * (docs/api/console-api.md §8 `GET /session`, §2.3 `GET /projects`), shared
 * by Server Components (layout guard, project selector) and unit tests.
 */
import { formatRole } from "./format";

export type SessionOrgSummary = {
  id: string;
  name: string;
  role: string;
};

export type SessionResponse = {
  user: { id: string; email: string; status: string };
  current_org: { id: string; name: string; status: string; created_at: string };
  role: string;
  csrf_token: string;
  orgs: SessionOrgSummary[];
};

export type ProjectSummary = {
  id: string;
  name: string;
  status: string;
  created_at: string;
  updated_at: string;
  archived_at: string | null;
};

export type DisplayUser = {
  initials: string;
  name: string;
  role: string;
};

/** First alphanumeric character of the email, uppercased ("?" when none). */
export function initialsFor(email: string | null | undefined): string {
  const match = (email ?? "").match(/[A-Za-z0-9\u4e00-\u9fff]/);
  return match ? match[0].toUpperCase() : "?";
}

/** Derives the Sidebar User Block identity from the session. */
export function displayUserFromSession(session: SessionResponse): DisplayUser {
  return {
    initials: initialsFor(session.user.email),
    name: session.user.email,
    role: formatRole(session.role),
  };
}

/** The current Organization name (session current_org, then org list, then "—"). */
export function currentOrgName(session: SessionResponse): string {
  if (session.current_org.name) return session.current_org.name;
  const summary = session.orgs.find((org) => org.id === session.current_org.id);
  return summary?.name ?? "—";
}

/**
 * Resolves the effective project id for the `?project=` context: the
 * requested project when it is an active project, otherwise the earliest
 * created active project (console-ia §3); undefined when there is none.
 */
export function resolveProjectId(
  projects: readonly ProjectSummary[],
  requested: string | null | undefined,
): string | undefined {
  if (requested) {
    const found = projects.find((p) => p.id === requested && p.status === "active");
    if (found) return found.id;
  }
  const active = projects
    .filter((p) => p.status === "active")
    .slice()
    .sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
  return active[0]?.id;
}

export function findProject(
  projects: readonly ProjectSummary[],
  projectId: string | null | undefined,
): ProjectSummary | undefined {
  if (!projectId) return undefined;
  return projects.find((p) => p.id === projectId);
}

/**
 * Validates a `GET /projects` response body into a project list. Unknown or
 * partial payloads (e.g. a stub endpoint) degrade to an empty list so the
 * header project selector shows its disabled "暂无项目" state instead of
 * crashing the shell.
 */
export function normaliseProjectList(payload: unknown): ProjectSummary[] {
  if (!payload || typeof payload !== "object") return [];
  const items = (payload as { items?: unknown }).items;
  if (!Array.isArray(items)) return [];
  const out: ProjectSummary[] = [];
  for (const raw of items) {
    if (!raw || typeof raw !== "object") continue;
    const p = raw as Record<string, unknown>;
    if (typeof p.id !== "string" || typeof p.name !== "string") continue;
    out.push({
      id: p.id,
      name: p.name,
      status: typeof p.status === "string" ? p.status : "active",
      created_at: typeof p.created_at === "string" ? p.created_at : "",
      updated_at: typeof p.updated_at === "string" ? p.updated_at : "",
      archived_at: typeof p.archived_at === "string" ? p.archived_at : null,
    });
  }
  return out;
}
