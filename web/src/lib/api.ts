/**
 * Console API fetch wrapper for Server Components and client interactions
 * (ADR-0016, docs/architecture/console-ia.md §4): same-origin fetches to the
 * Next.js BFF proxy (`/console/api/*`, rewritten to `CONSOLE_API_URL`).
 *
 * Server Components use `serverApiFetch` (in `lib/session.ts`) which forwards
 * the incoming Cookie header and generates an `x-request-id`; Client
 * Components use `apiFetch` (default same-origin credentials, `X-CSRF-Token`
 * from the SessionProvider on writes). Non-2xx responses throw an `ApiError`
 * carrying the parsed error envelope and request id.
 */
import {
  ApiError,
  errorEnvelopeFromBody,
  retryAfterSeconds,
  type ErrorEnvelope,
} from "./errors";
import { newRequestId } from "./requestId";

export { ApiError, isApiError } from "./errors";

/** Default upstream console-api URL when `CONSOLE_API_URL` is unset. */
export const DEFAULT_CONSOLE_API_URL = "http://127.0.0.1:8081";

/**
 * Effective CONSOLE_API_URL. Read dynamically so tests and runtime can
 * override it; Next.js inlines `NEXT_PUBLIC_`-free server env at runtime for
 * server code, while `next.config.ts` rewrites read the same variable at
 * config load time.
 */
export function consoleApiBaseUrl(): string {
  return (process.env.CONSOLE_API_URL ?? DEFAULT_CONSOLE_API_URL).replace(/\/+$/, "");
}

/**
 * Builds the console-api URL for a `/console/api` path. With a `baseUrl`
 * (server-side fetches) it returns an absolute URL targeting CONSOLE_API_URL;
 * without one (browser Client Components) it returns the same-origin relative
 * path, which Next.js rewrites to CONSOLE_API_URL (ADR-0016). A path that
 * already starts with `/console/api` is not prefixed twice.
 */
export function consoleApiUrl(path: string, baseUrl = ""): string {
  const cleanBase = baseUrl.replace(/\/+$/, "");
  const cleanPath = path.startsWith("/") ? path : `/${path}`;
  const prefixed =
    cleanPath.startsWith("/console/api/") || cleanPath === "/console/api"
      ? cleanPath
      : `/console/api${cleanPath}`;
  return `${cleanBase}${prefixed}`;
}

/** Whether an HTTP method is a console write (POST/PATCH/PUT/DELETE). */
export function isWriteMethod(method: string | undefined): boolean {
  if (!method) return false;
  switch (method.toUpperCase()) {
    case "POST":
    case "PATCH":
    case "PUT":
    case "DELETE":
      return true;
    default:
      return false;
  }
}

export type HeaderInput = {
  method?: string;
  body?: unknown;
  csrfToken?: string | null;
  cookie?: string | null;
  requestId?: string | null;
};

/** Builds the standard JSON request headers for a console-api call. */
export function buildRequestHeaders(input: HeaderInput): Headers {
  const headers = new Headers();
  headers.set("accept", "application/json");
  if (input.body !== undefined && input.body !== null) {
    headers.set("content-type", "application/json");
  }
  if (input.requestId) {
    headers.set("x-request-id", input.requestId);
  }
  if (input.cookie) {
    headers.set("cookie", input.cookie);
  }
  if (input.csrfToken && isWriteMethod(input.method)) {
    headers.set("x-csrf-token", input.csrfToken);
  }
  return headers;
}

function genericEnvelope(status: number, requestId: string | null): ErrorEnvelope {
  const message =
    status >= 500 ? "服务暂时不可用，请稍后重试" : "请求失败，请稍后重试";
  return {
    message,
    type: status >= 500 ? "server_error" : "invalid_request_error",
    param: null,
    code: status >= 500 ? "internal_error" : "invalid_request",
    request_id: requestId,
  };
}

/**
 * Parses a fetch Response as JSON. On a non-2xx status it throws an ApiError
 * built from the response's error envelope (falling back to a synthesised
 * envelope carrying the `x-request-id` header).
 */
export async function parseJsonResponse<T = unknown>(res: Response): Promise<T> {
  const requestId = res.headers.get("x-request-id");
  const text = await res.text();
  if (!res.ok) {
    const envelope = errorEnvelopeFromBody(text) ?? genericEnvelope(res.status, requestId);
    if (!envelope.request_id && requestId) {
      envelope.request_id = requestId;
    }
    throw new ApiError(res.status, envelope, retryAfterSeconds(res.headers.get("retry-after")));
  }
  if (!text) {
    return undefined as T;
  }
  try {
    return JSON.parse(text) as T;
  } catch {
    throw new ApiError(res.status, {
      message: "响应格式错误",
      type: "invalid_request_error",
      param: null,
      code: "invalid_request",
      request_id: requestId,
    });
  }
}

export type RequestJsonOptions = {
  method?: string;
  body?: unknown;
  csrfToken?: string | null;
  cookie?: string | null;
  requestId?: string | null;
  baseUrl?: string;
  signal?: AbortSignal;
  fetchImpl?: typeof fetch;
  /** Forwarded as the Origin header (Server Component writes, e.g. logout). */
  origin?: string | null;
  /** Extra headers merged after the standard ones (e.g. Idempotency-Key). */
  headers?: Record<string, string>;
};

/**
 * Calls `/console/api<path>` and returns the parsed JSON body. Throws an
 * ApiError on non-2xx responses.
 */
export async function requestJson<T = unknown>(
  path: string,
  options: RequestJsonOptions = {},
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
  if (options.headers) {
    for (const [key, value] of Object.entries(options.headers)) {
      headers.set(key, value);
    }
  }
  if (options.origin && isWriteMethod(method)) {
    headers.set("origin", options.origin);
  }
  let res: Response;
  try {
    // No explicit baseUrl → same-origin relative `/console/api/...` (browser
    // Client Components, proxied by the Next.js rewrite).
    res = await fetchImpl(consoleApiUrl(path, options.baseUrl), init);
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") {
      throw error;
    }
    throw new TypeError(error instanceof Error ? error.message : "network error");
  }
  return parseJsonResponse<T>(res);
}
