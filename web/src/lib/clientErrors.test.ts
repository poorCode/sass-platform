import { describe, expect, it } from "vitest";
import {
  MAX_MESSAGE_LENGTH,
  MAX_STACK_LENGTH,
  MAX_USER_AGENT_LENGTH,
  buildClientErrorPayload,
  createErrorDeduper,
  isAbsoluteUrl,
  normaliseRoute,
} from "./clientErrors";

describe("normaliseRoute", () => {
  it("keeps path and query, dropping the origin and fragment", () => {
    expect(normaliseRoute("http://127.0.0.1:3200/logs?request_id=req_1#detail")).toBe(
      "/logs?request_id=req_1",
    );
    expect(normaliseRoute("/keys?project=prj_1")).toBe("/keys?project=prj_1");
    expect(normaliseRoute("https://console.example.com/")).toBe("/");
  });

  it("rejects absolute URLs and empty input", () => {
    expect(isAbsoluteUrl("http://example.com/a")).toBe(true);
    expect(isAbsoluteUrl("//example.com/a")).toBe(true);
    expect(isAbsoluteUrl("/a")).toBe(false);
    expect(normaliseRoute("")).toBe("/");
    expect(normaliseRoute("not a path")).toBe("/");
    expect(normaliseRoute("javascript:alert(1)")).toBe("/");
  });
});

describe("buildClientErrorPayload", () => {
  it("builds the whitelisted client-errors payload", () => {
    const payload = buildClientErrorPayload({
      route: "http://127.0.0.1:3200/members?tab=invites",
      message: "boom",
      stack: "Error: boom\n    at x",
      requestId: "req_123",
      userAgent: "UA/1.0",
    });
    expect(payload).toEqual({
      route: "/members?tab=invites",
      message: "boom",
      stack: "Error: boom\n    at x",
      request_id: "req_123",
      user_agent: "UA/1.0",
    });
  });

  it("omits optional fields when absent and caps field lengths", () => {
    const payload = buildClientErrorPayload({
      route: "/",
      message: "x".repeat(MAX_MESSAGE_LENGTH + 100),
      stack: "s".repeat(MAX_STACK_LENGTH + 100),
      userAgent: "u".repeat(MAX_USER_AGENT_LENGTH + 100),
    });
    expect(payload.message).toHaveLength(MAX_MESSAGE_LENGTH);
    expect(payload.stack).toHaveLength(MAX_STACK_LENGTH);
    expect(payload.user_agent).toHaveLength(MAX_USER_AGENT_LENGTH);
    expect(payload.request_id).toBeUndefined();

    const minimal = buildClientErrorPayload({ route: "/", message: "m" });
    expect(minimal).toEqual({ route: "/", message: "m" });
  });

  it("falls back to a generic message for blank input", () => {
    expect(buildClientErrorPayload({ route: "/", message: "   " }).message).toBe("Unknown error");
  });
});

describe("createErrorDeduper", () => {
  it("reports each distinct route+message+stack once and ignores repeats", () => {
    const dedupe = createErrorDeduper();
    expect(dedupe.shouldReport("/keys", "boom", "s1")).toBe(true);
    expect(dedupe.shouldReport("/keys", "boom", "s1")).toBe(false);
    expect(dedupe.shouldReport("/keys", "boom", "s2")).toBe(true);
    expect(dedupe.shouldReport("/logs", "boom", "s1")).toBe(true);
    expect(dedupe.shouldReport("/keys", "other", "s1")).toBe(true);
  });

  it("bounds the number of remembered keys", () => {
    const dedupe = createErrorDeduper(2);
    expect(dedupe.shouldReport("/a", "m", "s")).toBe(true);
    expect(dedupe.shouldReport("/b", "m", "s")).toBe(true);
    expect(dedupe.shouldReport("/c", "m", "s")).toBe(true);
    // Oldest key was evicted, so it can be reported again.
    expect(dedupe.shouldReport("/a", "m", "s")).toBe(true);
    expect(dedupe.shouldReport("/c", "m", "s")).toBe(false);
  });
});
