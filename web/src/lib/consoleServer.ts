/**
 * Server-only helpers for the W2 console business pages (console-ia §4, §7):
 * a typed page-fetch result so a page renders an inline error card (message +
 * request_id) or a 403 no-permission card instead of crashing to the error
 * boundary, and a 401 (expired session mid-navigation) redirects to /login.
 *
 * Only imported by Server Components; Client Components use `lib/api.ts`.
 */
import { redirect } from "next/navigation";
import { ApiError } from "./errors";
import { userFacingError } from "./errors";
import { serverApiFetch } from "./session";

export type PageFailure =
  | { ok: false; kind: "forbidden"; status: number; message: string; requestId: string | null }
  | { ok: false; kind: "error"; status: number; message: string; requestId: string | null };

export type PageResult<T> = { ok: true; data: T } | PageFailure;

/** Maps any error to a page-level failure; 401 is handled separately. */
export function toPageFailure(error: unknown): PageFailure {
  const info = userFacingError(error);
  const status = error instanceof ApiError ? error.status : 0;
  if (status === 403) {
    return { ok: false, kind: "forbidden", status, message: info.message, requestId: info.requestId };
  }
  return { ok: false, kind: "error", status, message: info.message, requestId: info.requestId };
}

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

/** True when the failure is a 403 (render the no-permission card). */
export function isForbiddenFailure(result: PageResult<unknown>): result is PageFailure & { kind: "forbidden" } {
  return !result.ok && result.kind === "forbidden";
}

export type SearchParams = Record<string, string | string[] | undefined>;

/** First value of a Next.js searchParam entry ("" when absent). */
export function param(params: SearchParams, key: string): string {
  const value = params[key];
  if (Array.isArray(value)) return value[0] ?? "";
  return value ?? "";
}
