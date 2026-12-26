import { describe, expect, it } from "vitest";
import { isOpsHostAllowed, normalizeHost, parseAllowedOpsHosts } from "./opsHost";

describe("normalizeHost", () => {
  it("lower-cases and strips an IPv4 host port", () => {
    expect(normalizeHost("Ops.Example.COM:443")).toBe("ops.example.com");
  });

  it("strips the port from a bracketed IPv6 literal", () => {
    expect(normalizeHost("[::1]:3000")).toBe("[::1]");
  });

  it("leaves a bare IPv6 literal intact", () => {
    expect(normalizeHost("::1")).toBe("::1");
  });
});

describe("parseAllowedOpsHosts", () => {
  it("splits, trims, normalizes and drops empty entries", () => {
    expect(parseAllowedOpsHosts(" Ops.Example.com , ,ops2.example.com:8443 ")).toEqual([
      "ops.example.com",
      "ops2.example.com",
    ]);
  });

  it("returns an empty list for unset/empty values", () => {
    expect(parseAllowedOpsHosts(undefined)).toEqual([]);
    expect(parseAllowedOpsHosts("")).toEqual([]);
  });
});

describe("isOpsHostAllowed", () => {
  it("allows every host when OPS_ALLOWED_HOSTS is empty (local/E2E)", () => {
    expect(isOpsHostAllowed("127.0.0.1:3000", undefined)).toBe(true);
    expect(isOpsHostAllowed("console.example.com", "")).toBe(true);
    expect(isOpsHostAllowed(undefined, "")).toBe(true);
  });

  it("allows only the configured ops host (with or without port)", () => {
    expect(isOpsHostAllowed("ops.example.com", "ops.example.com")).toBe(true);
    expect(isOpsHostAllowed("ops.example.com:443", "ops.example.com")).toBe(true);
    expect(isOpsHostAllowed("OPS.example.com", "ops.example.com")).toBe(true);
  });

  it("rejects the public console host and other hosts", () => {
    expect(isOpsHostAllowed("console.example.com", "ops.example.com")).toBe(false);
    expect(isOpsHostAllowed("api.example.com", "ops.example.com")).toBe(false);
    expect(isOpsHostAllowed("", "ops.example.com")).toBe(false);
    expect(isOpsHostAllowed(null, "ops.example.com")).toBe(false);
  });

  it("supports multiple comma-separated hosts", () => {
    expect(isOpsHostAllowed("ops.staging.example.com", "ops.example.com, ops.staging.example.com")).toBe(true);
    expect(isOpsHostAllowed("other.example.com", "ops.example.com, ops.staging.example.com")).toBe(false);
  });
});
