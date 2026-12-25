import { describe, expect, it } from "vitest";
import {
  buildQueryString,
  mergeQuery,
  parseQuery,
  withProjectParam,
  withRangeParam,
} from "./query";

describe("buildQueryString", () => {
  it("skips empty, null and undefined values and keeps a stable key order", () => {
    expect(
      buildQueryString({ project: "prj_1", range: "7d", cursor: undefined, status: "" }),
    ).toBe("project=prj_1&range=7d");
    expect(buildQueryString({ cursor: null, q: "  " })).toBe("");
    expect(buildQueryString({ q: "abc" })).toBe("q=abc");
  });

  it("encodes reserved characters and preserves zero/false", () => {
    expect(buildQueryString({ request_id: "req_a b&c=d", limit: 50, verbose: false })).toBe(
      "request_id=req_a+b%26c%3Dd&limit=50&verbose=false",
    );
    expect(buildQueryString({ offset: 0 })).toBe("offset=0");
  });

  it("returns an empty string when there is nothing to encode", () => {
    expect(buildQueryString({})).toBe("");
  });
});

describe("parseQuery", () => {
  it("round-trips the output of buildQueryString", () => {
    const built = buildQueryString({ project: "prj_1", range: "30d", cursor: "djE6eA" });
    expect(parseQuery(built)).toEqual({ project: "prj_1", range: "30d", cursor: "djE6eA" });
    expect(parseQuery("?" + built)).toEqual({ project: "prj_1", range: "30d", cursor: "djE6eA" });
  });

  it("keeps non-string values as strings and drops the leading question mark", () => {
    expect(parseQuery("?a=1&b=two")).toEqual({ a: "1", b: "two" });
    expect(parseQuery("")).toEqual({});
  });
});

describe("mergeQuery", () => {
  it("sets, replaces and removes parameters", () => {
    const base = "?project=prj_1&range=7d";
    expect(mergeQuery(base, { project: "prj_2" })).toBe("?project=prj_2&range=7d");
    expect(mergeQuery(base, { range: undefined })).toBe("?project=prj_1");
    expect(mergeQuery(base, { range: "" })).toBe("?project=prj_1");
    expect(mergeQuery(base, { cursor: "c1" })).toBe("?project=prj_1&range=7d&cursor=c1");
    expect(mergeQuery("", { project: "prj_1" })).toBe("?project=prj_1");
    expect(mergeQuery("?project=prj_1", { project: undefined })).toBe("");
  });

  it("keeps the existing order and appends new keys at the end", () => {
    expect(mergeQuery("?b=2&a=1", { c: "3" })).toBe("?b=2&a=1&c=3");
    expect(mergeQuery("?b=2&a=1", { b: "9" })).toBe("?b=9&a=1");
  });
});

describe("URL query builders", () => {
  it("writes the project context", () => {
    expect(withProjectParam("?range=7d", "prj_1")).toBe("?range=7d&project=prj_1");
    expect(withProjectParam("?project=prj_1&range=7d", "prj_2")).toBe(
      "?project=prj_2&range=7d",
    );
    expect(withProjectParam("?range=7d", null)).toBe("?range=7d");
  });

  it("writes the time range while resetting pagination cursors", () => {
    expect(withRangeParam("?range=7d&cursor=abc", "30d")).toBe("?range=30d");
    expect(withRangeParam("", "24h")).toBe("?range=24h");
    expect(withRangeParam("?project=prj_1&range=7d", "7d")).toBe(
      "?project=prj_1&range=7d",
    );
  });
});
