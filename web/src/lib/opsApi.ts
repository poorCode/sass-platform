/**
 * Ops API fetch wrapper (docs/architecture/ops-console.md §2, §4-§5):
 * Client Components call the same-origin `/ops/api/*` path (Next.js rewrite →
 * OPS_API_URL) with the `__Host-ops_session` cookie; Server Components use
 * `serverOpsFetch` from `lib/opsSession.ts` (forwards cookies + x-request-id).
 * Every write sends `X-CSRF-Token`; non-2xx responses throw an `ApiError`
 * carrying the unified error envelope.
 */
import { buildRequestHeaders, parseJsonResponse } from "./api";
import type { RequestJsonOptions } from "./api";
import { newRequestId } from "./requestId";

export { ApiError, isApiError } from "./errors";

/** Default upstream ops-api URL when `OPS_API_URL` is unset. */
export const DEFAULT_OPS_API_URL = "http://127.0.0.1:8082";

/** Effective OPS_API_URL for server-side fetches. */
export function opsApiBaseUrl(): string {
  return (process.env.OPS_API_URL ?? DEFAULT_OPS_API_URL).replace(/\/+$/, "");
}

/**
 * Builds the ops-api URL for an `/ops/api` path. With a `baseUrl` it returns
 * an absolute URL; without one it returns the same-origin relative path used
 * by browser Client Components (rewritten by next.config.ts).
 */
export function opsApiUrl(path: string, baseUrl = ""): string {
  const cleanBase = baseUrl.replace(/\/+$/, "");
  const cleanPath = path.startsWith("/") ? path : `/${path}`;
  const prefixed =
    cleanPath.startsWith("/ops/api/") || cleanPath === "/ops/api"
      ? cleanPath
      : `/ops/api${cleanPath}`;
  return `${cleanBase}${prefixed}`;
}

export type OpsRequestOptions = Omit<RequestJsonOptions, "baseUrl">;

/**
 * Calls `/ops/api<path>` and returns the parsed JSON body. Throws an ApiError
 * on non-2xx responses. Without `baseUrl` the request is same-origin relative
 * (browser Client Components); Server Components pass the ops-api base URL.
 */
export async function opsRequestJson<T = unknown>(
  path: string,
  options: OpsRequestOptions = {},
): Promise<T> {
  const method = (options.method ?? "GET").toUpperCase();
  const fetchImpl = options.fetchImpl ?? fetch;
  const requestId = options.requestId ?? newRequestId();
  const headers = buildRequestHeaders({
    method,
    body: options.body,
    csrfToken: options.csrfToken,
    cookie: options.cookie,
    requestId,
  });
  const init: RequestInit = {
    method,
    headers,
    credentials: "same-origin",
    cache: "no-store",
    signal: options.signal,
    redirect: "manual",
  };
  if (options.body !== undefined && options.body !== null) {
    init.body = JSON.stringify(options.body);
  }
  if (options.origin && method !== "GET" && method !== "HEAD") {
    headers.set("origin", options.origin);
  }
  let res: Response;
  try {
    res = await fetchImpl(opsApiUrl(path, options.baseUrl), init);
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") {
      throw error;
    }
    throw new TypeError(error instanceof Error ? error.message : "network error");
  }
  return parseJsonResponse<T>(res);
}
