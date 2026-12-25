/**
 * Server-only ops session helpers (docs/architecture/ops-console.md §5):
 * forwards the incoming Cookie header to `ops-api`, generates an `x-request-id`
 * and turns a 401 from `GET /ops/api/session` into a redirect to `/ops/login`.
 * Imported only by Server Components (the `(ops)` layout and pages).
 */
import { io } from "next/cache";
import { redirect } from "next/navigation";
import { ApiError } from "./errors";
import { opsApiBaseUrl, opsRequestJson } from "./opsApi";
import type { OpsSessionResponse } from "./opsModel";
import { incomingCookieHeader, incomingSiteOrigin } from "./session";
import { newRequestId } from "./requestId";

export type ServerOpsFetchOptions = {
  method?: string;
  body?: unknown;
  csrfToken?: string | null;
  requestId?: string | null;
};

/**
 * Server-side `/ops/api` fetch: forwards the incoming Cookie header (the
 * `__Host-ops_session` cookie is host-only and scoped to the Next origin),
 * generates an `x-request-id`, and for writes sets the Origin header.
 */
export async function serverOpsFetch<T = unknown>(
  path: string,
  options: ServerOpsFetchOptions = {},
): Promise<T> {
  await io();
  const cookie = await incomingCookieHeader();
  const method = (options.method ?? "GET").toUpperCase();
  const origin = method === "GET" || method === "HEAD" ? null : await incomingSiteOrigin();
  return opsRequestJson<T>(path, {
    method,
    body: options.body,
    csrfToken: options.csrfToken,
    cookie,
    origin,
    requestId: options.requestId ?? newRequestId(),
    baseUrl: opsApiBaseUrl(),
  });
}

/**
 * Fetches the current ops session; returns null on 401 and rethrows other
 * errors so the nearest error boundary renders them.
 */
export async function fetchOpsSession(): Promise<OpsSessionResponse | null> {
  try {
    return await serverOpsFetch<OpsSessionResponse>("/session");
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      return null;
    }
    throw error;
  }
}

/** `(ops)` layout guard: session or redirect to `/ops/login` on 401. */
export async function requireOpsSession(): Promise<OpsSessionResponse> {
  const session = await fetchOpsSession();
  if (!session) {
    redirect("/ops/login");
  }
  return session;
}

/** `/ops/login` helper: returns the session when already logged in. */
export async function optionalOpsSession(): Promise<OpsSessionResponse | null> {
  try {
    return await fetchOpsSession();
  } catch {
    return null;
  }
}

/**
 * Runs a page's Server Component fetch; a 401 (expired/revoked session)
 * redirects to `/ops/login` (ops-console §5: 401 → 重定向 `/ops/login`),
 * other errors propagate to the ops error boundary.
 */
export async function opsPageFetch<T>(path: string): Promise<T> {
  try {
    return await serverOpsFetch<T>(path);
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      redirect("/ops/login");
    }
    throw error;
  }
}
