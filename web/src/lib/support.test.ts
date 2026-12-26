import { describe, expect, it } from "vitest";
import {
  buildSupportMailto,
  hasSupportEntry,
  resolveSupportConfig,
  supportHref,
} from "./support";

describe("resolveSupportConfig", () => {
  it("reads and trims SUPPORT_EMAIL / SUPPORT_LINK", () => {
    expect(
      resolveSupportConfig({ SUPPORT_EMAIL: " help@example.com ", SUPPORT_LINK: "https://example.com/support" }),
    ).toEqual({ email: "help@example.com", link: "https://example.com/support" });
  });

  it("treats empty/whitespace values as unset", () => {
    expect(resolveSupportConfig({ SUPPORT_EMAIL: "  ", SUPPORT_LINK: "" })).toEqual({});
    expect(resolveSupportConfig({})).toEqual({});
  });
});

describe("hasSupportEntry", () => {
  it("is false when neither email nor link is configured", () => {
    expect(hasSupportEntry(undefined)).toBe(false);
    expect(hasSupportEntry({})).toBe(false);
  });

  it("is true when email or link is configured", () => {
    expect(hasSupportEntry({ email: "a@b.c" })).toBe(true);
    expect(hasSupportEntry({ link: "https://example.com" })).toBe(true);
  });
});

describe("buildSupportMailto", () => {
  it("includes the request id in the pre-filled subject", () => {
    const href = buildSupportMailto("help@example.com", "req_01ABC");
    expect(href.startsWith("mailto:help@example.com?subject=")).toBe(true);
    const subject = decodeURIComponent(href.split("?subject=")[1]);
    expect(subject).toContain("需要帮助");
    expect(subject).toContain("req_01ABC");
  });

  it("omits the request id when absent or blank", () => {
    const href = buildSupportMailto("help@example.com");
    expect(decodeURIComponent(href.split("?subject=")[1])).toBe("需要帮助？");
    expect(buildSupportMailto("help@example.com", "  ")).toBe(href);
  });
});

describe("supportHref", () => {
  it("prefers the mailto email over the support link", () => {
    const r = supportHref({ email: "help@example.com", link: "https://example.com/help" }, "req_x");
    expect(r?.external).toBe(false);
    expect(r?.href.startsWith("mailto:help@example.com?subject=")).toBe(true);
  });

  it("falls back to the external support link", () => {
    expect(supportHref({ link: "https://example.com/help" })).toEqual({
      href: "https://example.com/help",
      external: true,
    });
  });

  it("returns null when unconfigured", () => {
    expect(supportHref(undefined)).toBeNull();
    expect(supportHref({})).toBeNull();
  });
});
