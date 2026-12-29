/**
 * Server-only page-loading helpers for the console Server Component pages
 * (console-ia §4, §7): `pageFetch` wraps `serverApiFetch` into a
 * `PageResult` so a 401 (expired session mid-navigation) redirects to
 * `/login` while 403 and other failures come back as a `PageFailure` the page
 * renders with `PageFailureView`; `loadProjectContext` resolves the `?project=`
 * context the keys / usage / logs pages share.
 *
 * Only imported by Server Components; Client Components use `lib/api.ts`.
 */
import { redirect } from "next/navigation";
import { ApiError } from "./errors";
import {
  firstFailure,
  toPageFailure,
  type PageFailure,
  type PageResult,
} from "./pageResult";
import {
  findProject,
  normaliseProjectList,
  resolveProjectId,
  type ProjectSummary,
} from "./sessionModel";
import { serverApiFetch } from "./session";
import { firstParam, type SearchParams } from "./query";
import type { ProjectListResp } from "./consoleTypes";

export type { PageFailure, PageResult };
export { firstFailure };

/**
 * Runs a Server Component `GET /console/api<path>` fetch: 401 redirects to
 * `/login`; 403 and other failures are returned as a `PageFailure` so the
 * page renders an inline error / no-permission card.
 */
export async function pageFetch<T>(path: string): Promise<PageResult<T>> {
  try {
    const data = await serverApiFetch<T>(path);
    return { ok: true, data };
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      redirect("/login");
    }
    return toPageFailure(error);
  }
}

/** The project context of the keys / usage / logs pages (`?project=`). */
export type ProjectContext = {
  projectId: string | undefined;
  project: ProjectSummary | undefined;
};

/**
 * Fetches the Organization's projects (for the header selector and the page
 * context) and resolves the `?project=` context: the requested project when it
 * is active, otherwise the earliest created active project (console-ia §3).
 */
export async function loadProjectContext(
  requested: string | null | undefined,
): Promise<PageResult<ProjectContext>> {
  const projectsRes = await pageFetch<ProjectListResp>("/projects?limit=100");
  if (!projectsRes.ok) return projectsRes;
  const projects = normaliseProjectList(projectsRes.data);
  const projectId = resolveProjectId(projects, requested);
  return { ok: true, data: { projectId, project: findProject(projects, projectId) } };
}

export type { SearchParams };
export { firstParam as param };
