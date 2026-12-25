import { describe, expect, it } from "vitest";
import { isRequestId, newRequestId } from "./requestId";

describe("newRequestId", () => {
  it("returns req_ + 26 uppercase Crockford base32 characters", () => {
    const id = newRequestId(1_700_000_000_000, () => 0);
    expect(id).toMatch(/^req_[0-9A-HJKMNP-TV-Z]{26}$/);
    expect(isRequestId(id)).toBe(true);
  });

  it("encodes the timestamp monotonically (later time sorts later)", () => {
    const early = newRequestId(1_700_000_000_000, () => 0);
    const later = newRequestId(1_700_000_001_000, () => 0);
    expect(early < later).toBe(true);
  });

  it("produces different ids for different entropy", () => {
    const a = newRequestId(1_700_000_000_000, () => 0);
    const b = newRequestId(1_700_000_000_000, () => 0.5);
    expect(a).not.toBe(b);
  });

  it("produces unique ids across calls", () => {
    const ids = new Set(Array.from({ length: 50 }, () => newRequestId()));
    expect(ids.size).toBe(50);
  });
});

describe("isRequestId", () => {
  it("rejects malformed ids", () => {
    expect(isRequestId("")).toBe(false);
    expect(isRequestId("req_123")).toBe(false);
    expect(isRequestId("abc_01ARZ3NDEKTSV4RRFFQ69G5FAV")).toBe(false);
    expect(isRequestId("req_01arz3ndektsv4rrffq69g5fav")).toBe(false);
  });
});
