/**
 * URL query-string helpers for the console's URL-driven list/filter state
 * (ADR-0016: filters, pagination and range live in the URL so Server
 * Components re-fetch and links are shareable).
 */

export type QueryValue = string | number | boolean | null | undefined;
export type QueryParams = Record<string, QueryValue>;

function isEmpty(value: QueryValue): boolean {
  if (value === null || value === undefined) return true;
  if (typeof value === "string") return value.trim() === "";
  return false;
}

/**
 * Serialises query parameters in insertion order, omitting empty, null and
 * undefined values. Returns "" when nothing remains (or the joined pairs
 * without a leading "?").
 */
export function buildQueryString(params: QueryParams): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (isEmpty(value)) continue;
    search.append(key, String(value));
  }
  return search.toString();
}

/** A Next.js App Router `searchParams` map (one value or repeated values). */
export type SearchParams = Record<string, string | string[] | undefined>;

/**
 * First value of a Next.js searchParam entry ("" when absent). The single
 * reader for both console and ops Server Component pages.
 */
export function firstParam(params: SearchParams, key: string): string {
  const value = params[key];
  if (Array.isArray(value)) return value[0] ?? "";
  return value ?? "";
}

/** Parses a query string (with or without leading "?") into a flat map. */
export function parseQuery(input: string): Record<string, string> {
  const out: Record<string, string> = {};
  const raw = input.startsWith("?") ? input.slice(1) : input;
  if (!raw) return out;
  for (const [key, value] of new URLSearchParams(raw)) {
    out[key] = value;
  }
  return out;
}

/**
 * Merges updates into an existing query string, keeping the existing key
 * order; `undefined`/`null`/empty-string values remove the key. Returns the
 * result with a leading "?" (or "" when no parameters remain).
 */
export function mergeQuery(current: string, updates: QueryParams): string {
  const raw = current.startsWith("?") ? current.slice(1) : current;
  const search = new URLSearchParams(raw);
  for (const [key, value] of Object.entries(updates)) {
    if (isEmpty(value)) {
      search.delete(key);
    } else {
      search.set(key, String(value));
    }
  }
  const serialized = search.toString();
  return serialized ? `?${serialized}` : "";
}

/** Sets (or clears) the `project` query parameter. */
export function withProjectParam(current: string, projectId: string | null | undefined): string {
  return mergeQuery(current, { project: projectId ?? undefined });
}

/** Sets the `range` parameter and resets any pagination cursors. */
export function withRangeParam(current: string, range: string): string {
  return mergeQuery(current, { range, cursor: undefined });
}
