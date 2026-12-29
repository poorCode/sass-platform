/**
 * Cursor-pagination trail helpers (docs/api/console-api.md §4): the API only
 * returns `next_cursor`, so page numbers are derived from the ordered list of
 * cursors visited so far ("trail"): page N's cursor is the last entry of a
 * trail of length N − 1, and page 1 has an empty trail.
 *
 * The trail is serialised into the URL cursor parameter as comma-separated
 * opaque cursors (the opaque cursor is base64url, which never contains a
 * comma), so numbered page navigation stays shareable and survives reloads.
 */

/** Parses a comma-separated cursor trail parameter (empty → page 1). */
export function parseCursorTrail(raw: string | null | undefined): string[] {
  if (!raw) return [];
  return raw
    .split(",")
    .map((part) => part.trim())
    .filter((part) => part !== "");
}

/** Serialises a cursor trail for the URL ("" for page 1). */
export function serializeCursorTrail(trail: readonly string[]): string {
  return trail.join(",");
}

/** Current 1-based page number for a trail (page 1 = empty trail). */
export function cursorPage(trail: readonly string[]): number {
  return trail.length + 1;
}

/** Cursor to send to the API for the current page ("" for page 1). */
export function activeCursor(trail: readonly string[]): string {
  return trail.length > 0 ? trail[trail.length - 1] : "";
}

/**
 * Trail extended with the API's `next_cursor` (the cursor of the following
 * page) when there is one. This is the set of cursors currently known, so
 * page numbers 1..knownTrail.length+1 can all be navigated directly.
 */
export function knownCursorTrail(trail: readonly string[], nextCursor: string | null | undefined): string[] {
  if (!nextCursor) return [...trail];
  return [...trail, nextCursor];
}

/**
 * Trail for a target page within the known trail: page 1 is `[]`, page N is
 * the first N − 1 cursors. Target pages beyond the known trail stay on the
 * last known page.
 */
export function trailForPage(knownTrail: readonly string[], page: number): string[] {
  if (page <= 1) return [];
  return knownTrail.slice(0, Math.min(page - 1, knownTrail.length));
}

/** Total page count known from the trail plus a possible next page. */
export function cursorTotalPages(trail: readonly string[], nextCursor: string | null | undefined): number {
  return knownCursorTrail(trail, nextCursor).length + 1;
}

export type CursorPaginationState = {
  /** Current 1-based page number. */
  page: number;
  /** Highest page reachable from the known cursors (total count is unknown). */
  totalPages: number;
  /** Trails for pages 1..totalPages, in page order. */
  pageTrails: string[][];
};

/**
 * Everything a numbered Pagination needs from the current URL trail and the
 * API's `next_cursor`: the current page, the known page count and the trail
 * to serialise for each page.
 */
export function cursorPaginationState(
  trail: readonly string[],
  nextCursor: string | null | undefined,
): CursorPaginationState {
  const known = knownCursorTrail(trail, nextCursor);
  const totalPages = known.length + 1;
  const pageTrails = Array.from({ length: totalPages }, (_, index) => trailForPage(known, index + 1));
  return { page: trail.length + 1, totalPages, pageTrails };
}

/**
 * Cursor state read from the URL `?cursor=` value in one step: the trail for
 * the current page and the active cursor to send to the API ("" on page 1).
 */
export type CursorRequest = {
  trail: string[];
  /** Cursor to send to the API for the current page ("" for page 1). */
  cursor: string;
};

/** Parses the URL `?cursor=` value into the current page's trail + API cursor. */
export function readCursor(raw: string | null | undefined): CursorRequest {
  const trail = parseCursorTrail(raw);
  return { trail, cursor: activeCursor(trail) };
}

/**
 * Resolved pager for a list page: the current page, the known page count and
 * the serialized `?cursor=` value for every page. Callers pass `cursorForPage`
 * straight to their URL builder instead of indexing `pageTrails` and
 * serializing the trail themselves.
 */
export type CursorPager = CursorPaginationState & {
  /** Serialized `?cursor=` value for `page` (1..totalPages); "" for page 1. */
  cursorForPage: (page: number) => string;
};

/** Builds the resolved pager state from the URL trail and the API's next_cursor. */
export function cursorPager(
  trail: readonly string[],
  nextCursor: string | null | undefined,
): CursorPager {
  const state = cursorPaginationState(trail, nextCursor);
  return {
    ...state,
    cursorForPage: (page: number) => serializeCursorTrail(state.pageTrails[page - 1] ?? []),
  };
}
