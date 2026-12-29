import { describe, expect, it } from "vitest";
import {
  activeCursor,
  cursorPage,
  cursorPager,
  cursorPaginationState,
  cursorTotalPages,
  knownCursorTrail,
  parseCursorTrail,
  readCursor,
  serializeCursorTrail,
  trailForPage,
} from "./cursorPagination";

describe("cursor pagination trail", () => {
  it("round-trips trails and parses empty/malformed input as page 1", () => {
    expect(parseCursorTrail("")).toEqual([]);
    expect(parseCursorTrail(null)).toEqual([]);
    expect(parseCursorTrail(" , ,")).toEqual([]);
    expect(parseCursorTrail("a")).toEqual(["a"]);
    expect(parseCursorTrail("a,b,c")).toEqual(["a", "b", "c"]);
    expect(serializeCursorTrail(["a", "b"])).toBe("a,b");
    expect(serializeCursorTrail([])).toBe("");
  });

  it("derives the page number, active cursor and known trail", () => {
    const trail = ["c1", "c2"];
    expect(cursorPage(trail)).toBe(3);
    expect(activeCursor(trail)).toBe("c2");
    expect(activeCursor([])).toBe("");
    expect(knownCursorTrail(trail, "c3")).toEqual(["c1", "c2", "c3"]);
    expect(knownCursorTrail(trail, null)).toEqual(trail);
    expect(cursorTotalPages(trail, "c3")).toBe(4);
    expect(cursorTotalPages(trail, null)).toBe(3);
    expect(cursorTotalPages([], null)).toBe(1);
    expect(cursorTotalPages([], "c1")).toBe(2);
  });

  it("builds pagination state from a trail and next cursor", () => {
    expect(cursorPaginationState(["c1"], "c2")).toEqual({
      page: 2,
      totalPages: 3,
      pageTrails: [[], ["c1"], ["c1", "c2"]],
    });
    expect(cursorPaginationState([], null)).toEqual({ page: 1, totalPages: 1, pageTrails: [[]] });
  });

  it("builds the trail for a target page within the known trail", () => {
    const known = ["c1", "c2", "c3"];
    expect(trailForPage(known, 1)).toEqual([]);
    expect(trailForPage(known, 2)).toEqual(["c1"]);
    expect(trailForPage(known, 3)).toEqual(["c1", "c2"]);
    expect(trailForPage(known, 4)).toEqual(["c1", "c2", "c3"]);
    expect(trailForPage(known, 99)).toEqual(["c1", "c2", "c3"]);
  });
});

describe("readCursor and cursorPager", () => {
  it("reads the URL cursor into the trail and API cursor in one step", () => {
    expect(readCursor(null)).toEqual({ trail: [], cursor: "" });
    expect(readCursor("")).toEqual({ trail: [], cursor: "" });
    expect(readCursor("c1")).toEqual({ trail: ["c1"], cursor: "c1" });
    expect(readCursor("c1, c2")).toEqual({ trail: ["c1", "c2"], cursor: "c2" });
  });

  it("exposes the serialized cursor value per page", () => {
    const pager = cursorPager(["c1"], "c2");
    expect(pager.page).toBe(2);
    expect(pager.totalPages).toBe(3);
    expect(pager.cursorForPage(1)).toBe("");
    expect(pager.cursorForPage(2)).toBe("c1");
    expect(pager.cursorForPage(3)).toBe("c1,c2");
    // Out-of-range pages degrade to "" (page 1) rather than throwing.
    expect(pager.cursorForPage(99)).toBe("");
    const single = cursorPager([], null);
    expect(single.cursorForPage(1)).toBe("");
  });
});
