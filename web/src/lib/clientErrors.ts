/**
 * Console frontend error reporting payload helpers
 * (docs/operations/observability.md §6, docs/api/console-api.md §2.1):
 * Next.js `app/error.tsx` + global `window.onerror` / `unhandledrejection`
 * dedupe the same error and POST `{route, message, stack?, request_id?,
 * user_agent}` to `/console/api/client-errors`; failures are silent.
 */

export const MAX_MESSAGE_LENGTH = 1024; // 1KB
export const MAX_STACK_LENGTH = 8192; // 8KB
export const MAX_USER_AGENT_LENGTH = 512;

export type ClientErrorInput = {
  route: string;
  message: string;
  stack?: string | null;
  requestId?: string | null;
  userAgent?: string | null;
};

export type ClientErrorPayload = {
  route: string;
  message: string;
  stack?: string;
  request_id?: string;
  user_agent?: string;
};

/** True for URLs with a scheme or protocol-relative `//host` form. */
export function isAbsoluteUrl(value: string): boolean {
  return /^[a-z][a-z0-9+.-]*:/i.test(value) || value.startsWith("//");
}

/**
 * Normalises a location/route to a path (+ query, no fragment). Absolute
 * URLs are reduced to their pathname+search so the whitelist rule "route
 * rejects absolute URLs" holds; anything that is not a path becomes "/".
 */
export function normaliseRoute(route: string | null | undefined): string {
  if (!route) return "/";
  let raw = route.trim();
  if (!raw) return "/";
  if (isAbsoluteUrl(raw)) {
    try {
      const url = new URL(raw, "http://localhost");
      raw = url.pathname + url.search;
    } catch {
      return "/";
    }
  }
  if (!raw.startsWith("/")) return "/";
  const hash = raw.indexOf("#");
  if (hash >= 0) raw = raw.slice(0, hash);
  return raw || "/";
}

function cap(value: string | null | undefined, max: number): string | undefined {
  if (!value) return undefined;
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  return trimmed.length > max ? trimmed.slice(0, max) : trimmed;
}

/** Builds the client-errors request body with whitelisted, capped fields. */
export function buildClientErrorPayload(input: ClientErrorInput): ClientErrorPayload {
  const payload: ClientErrorPayload = {
    route: normaliseRoute(input.route),
    message: cap(input.message, MAX_MESSAGE_LENGTH) ?? "Unknown error",
  };
  const stack = cap(input.stack, MAX_STACK_LENGTH);
  if (stack) payload.stack = stack;
  const requestId = cap(input.requestId, 128);
  if (requestId) payload.request_id = requestId;
  const userAgent = cap(input.userAgent, MAX_USER_AGENT_LENGTH);
  if (userAgent) payload.user_agent = userAgent;
  return payload;
}

export type ErrorDeduper = {
  /** Returns true the first time a (route, message, stack) triple is seen. */
  shouldReport: (route: string, message: string, stack?: string | null) => boolean;
};

/**
 * Bounded set of seen error keys so each distinct error is reported at most
 * once per page lifetime (docs/operations/observability.md §6).
 */
export function createErrorDeduper(maxEntries = 50): ErrorDeduper {
  const seen = new Set<string>();
  return {
    shouldReport(route, message, stack) {
      const key = `${route}\u0000${message}\u0000${stack ?? ""}`;
      if (seen.has(key)) return false;
      seen.add(key);
      if (seen.size > maxEntries) {
        const oldest = seen.values().next().value;
        if (oldest !== undefined) seen.delete(oldest);
      }
      return true;
    },
  };
}
