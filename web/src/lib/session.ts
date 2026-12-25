/**
 * Server-only console session helpers (docs/architecture/console-ia.md §4,
 * ADR-0016): forwards the incoming session cookie to `console-api`, sends a
 * freshly generated `x-request-id`, and turns a 401 from `GET /session` into
 * `redirect('/login')`.
 *
 * Only imported by Server Components (layouts/pages); Client Components get
 * the session data via props from the `(app)` layout. Kept in a separate
 * module from `lib/api.ts` because that file also runs in the browser.
 */
import { io } from "next/cache";
import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";
import { ApiError, consoleApiBaseUrl, requestJson } from "./api";
import { newRequestId } from "./requestId";
import type { SessionResponse } from "./sessionModel";

/** Cookie header value of the incoming browser request ("" when none). */
export async function incomingCookieHeader(): Promise<string> {
  const store = await cookies();
  return store
    .getAll()
    .map((c) => `${c.name}=${c.value}`)
    .join("; ");
}

/** The browser Origin derived from the incoming Host header (for writes). */
export async function incomingSiteOrigin(): Promise<string> {
  const h = await headers();
  const host = h.get("x-forwarded-host") ?? h.get("host");
  if (!host) return "";
  const proto = h.get("x-forwarded-proto") ?? "http";
  return `${proto}://${host}`;
}

export type ServerFetchOptions = {
  method?: string;
  body?: unknown;
  csrfToken?: string | null;
  requestId?: string | null;
};

/**
 * Server-side `/console/api` fetch: forwards the incoming Cookie header,
 * generates an `x-request-id`, and (for writes) sets the Origin header so the
 * CSRF Origin check matches the browser's site origin.
 */
export async function serverApiFetch<T = unknown>(
  path: string,
  options: ServerFetchOptions = {},
): Promise<T> {
  // Reading request headers suspends prerendering; `io()` before the
  // synchronous `newRequestId()` (Date.now/random) then excludes the fetch
  // from any runtime prerender (cacheComponents semantics).
  await io();
  const cookie = await incomingCookieHeader();
  const method = (options.method ?? "GET").toUpperCase();
  const origin = method === "GET" || method === "HEAD" ? null : await incomingSiteOrigin();
  return requestJson<T>(path, {
    method,
    body: options.body,
    csrfToken: options.csrfToken,
    cookie,
    origin,
    requestId: options.requestId ?? newRequestId(),
    baseUrl: consoleApiBaseUrl(),
  });
}

/**
 * Fetches the current session for Server Components. Returns null when the
 * caller is unauthenticated (401) and rethrows other errors so the nearest
 * error boundary can render them.
 */
export async function fetchSession(): Promise<SessionResponse | null> {
  try {
    return await serverApiFetch<SessionResponse>("/session");
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) {
      return null;
    }
    throw error;
  }
}

/**
 * `(app)` layout guard: returns the session or redirects to `/login` on 401
 * (docs/architecture/console-ia.md §4).
 */
export async function requireSession(): Promise<SessionResponse> {
  const session = await fetchSession();
  if (!session) {
    redirect("/login");
  }
  return session;
}

/**
 * `(auth)` page helper: returns the session when already logged in so the
 * page can redirect to `/` (console-ia §5.8: 已登录访问 `/login` → 跳 `/`).
 */
export async function optionalSession(): Promise<SessionResponse | null> {
  try {
    return await fetchSession();
  } catch {
    return null;
  }
}
