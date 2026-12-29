/**
 * Pure page-load result helpers (console-ia §4, §7): the failure shape a
 * Server Component page renders instead of crashing to the error boundary, and
 * the first-failure scan shared by pages with several parallel fetches. No
 * React or Next.js imports so Vitest covers it directly (T-WEB-01).
 */
import { ApiError, userFacingError } from "./errors";

export type PageFailure =
  | { ok: false; kind: "forbidden"; status: number; message: string; requestId: string | null }
  | { ok: false; kind: "error"; status: number; message: string; requestId: string | null };

export type PageResult<T> = { ok: true; data: T } | PageFailure;

/** Maps any error to a page-level failure; 401 is handled by the fetch wrapper. */
export function toPageFailure(error: unknown): PageFailure {
  const info = userFacingError(error);
  const status = error instanceof ApiError ? error.status : 0;
  if (status === 403) {
    return { ok: false, kind: "forbidden", status, message: info.message, requestId: info.requestId };
  }
  return { ok: false, kind: "error", status, message: info.message, requestId: info.requestId };
}

/** True when the failure is a 403 (render the no-permission card). */
export function isForbiddenFailure(
  result: PageResult<unknown>,
): result is PageFailure & { kind: "forbidden" } {
  return !result.ok && result.kind === "forbidden";
}

/**
 * Returns the first failed result of a page's parallel fetches, or null when
 * every fetch succeeded. The returned failure feeds `PageFailureView`.
 */
export function firstFailure(results: readonly PageResult<unknown>[]): PageFailure | null {
  for (const result of results) {
    if (!result.ok) return result;
  }
  return null;
}
