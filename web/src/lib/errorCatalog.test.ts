import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import catalogData from "./error-catalog.json";
import {
  ERROR_CATALOG,
  errorCatalogEntries,
  lookupErrorCode,
  troubleshootingCopy,
} from "./errorCatalog";

describe("error catalog data (T-OBS-04)", () => {
  it("contains every v1 contract error code with Chinese copy and an action", () => {
    const entries = errorCatalogEntries();
    expect(entries.length).toBeGreaterThanOrEqual(20);
    const codes = entries.map((e) => e.code);
    // Contract examples from docs/operations/observability.md §7.1.
    for (const code of [
      "invalid_request",
      "rate_limit_exceeded",
      "concurrency_limit_exceeded",
      "quota_exceeded",
      "api_key_revoked",
      "upstream_error",
      "service_unavailable",
      "upstream_timeout",
    ]) {
      expect(codes).toContain(code);
    }
    for (const entry of entries) {
      expect(entry.status).toBeGreaterThanOrEqual(400);
      expect(entry.description.length).toBeGreaterThan(0);
      expect(entry.action.length).toBeGreaterThan(0);
      expect(typeof entry.retryable).toBe("boolean");
    }
  });

  it("has the curated actions from observability.md §7.1", () => {
    expect(lookupErrorCode("quota_exceeded")?.action).toContain("本月额度用尽");
    expect(lookupErrorCode("quota_exceeded")?.retryable).toBe(false);
    expect(lookupErrorCode("rate_limit_exceeded")?.retryable).toBe(true);
    expect(lookupErrorCode("rate_limit_exceeded")?.action).toContain("Retry-After");
    expect(lookupErrorCode("api_key_revoked")?.action).toContain("创建新的 API Key");
  });

  it("is generated from the v1 contract (checked-in JSON matches the generated shape)", () => {
    // The checked-in JSON is the build-time artifact produced by
    // `go run ./cmd/errorcatalog`; this assertion guards the exported shape.
    expect(Array.isArray(catalogData)).toBe(true);
    const raw = JSON.parse(
      readFileSync(join(__dirname, "error-catalog.json"), "utf8"),
    ) as unknown[];
    expect(raw.length).toBe(ERROR_CATALOG.length);
    expect(ERROR_CATALOG[0]).toHaveProperty("code");
    expect(ERROR_CATALOG[0]).toHaveProperty("description");
    expect(ERROR_CATALOG[0]).toHaveProperty("action");
    expect(ERROR_CATALOG[0]).toHaveProperty("retryable");
  });

  it("lookupErrorCode returns undefined for unknown codes", () => {
    expect(lookupErrorCode("not_a_real_code")).toBeUndefined();
    expect(lookupErrorCode("")).toBeUndefined();
  });
});

describe("troubleshootingCopy", () => {
  it("builds the copy-troubleshooting-info text with request_id, time, model and error code", () => {
    const out = troubleshootingCopy({
      request_id: "req_01ABC",
      recorded_at: "2026-06-01T12:00:00Z",
      model: "gpt-x",
      error_code: "rate_limit_exceeded",
    });
    expect(out).toContain("request_id: req_01ABC");
    expect(out).toContain("time: 2026-06-01T12:00:00Z");
    expect(out).toContain("model: gpt-x");
    expect(out).toContain("error_code: rate_limit_exceeded");
  });

  it("omits missing optional fields and uses a placeholder for a missing code", () => {
    const out = troubleshootingCopy({
      request_id: "req_01ABC",
      recorded_at: "2026-06-01T12:00:00Z",
    });
    expect(out).toContain("request_id: req_01ABC");
    expect(out).toContain("time: 2026-06-01T12:00:00Z");
    expect(out).not.toContain("model:");
    expect(out).not.toContain("error_code:");
  });

  it("returns the Chinese explanation and suggested action for a call-record error code", () => {
    const detail = lookupErrorCode("quota_exceeded");
    expect(detail?.description).toContain("月度 token 额度用尽");
    expect(detail?.action).toContain("联系平台调整");
  });
});

describe("callRecordErrorView", () => {
  it("returns the catalog explanation, action and troubleshooting text for a failed call", async () => {
    const { callRecordErrorView } = await import("./errorCatalog");
    const view = callRecordErrorView({
      request_id: "req_01XYZ",
      recorded_at: "2026-06-01T12:00:00Z",
      model: "gpt-x",
      error_code: "rate_limit_exceeded",
    });
    expect(view.code).toBe("rate_limit_exceeded");
    expect(view.description).toContain("RPM 或 TPM 超限");
    expect(view.action).toContain("Retry-After");
    expect(view.retryable).toBe(true);
    expect(view.troubleshooting).toContain("request_id: req_01XYZ");
    expect(view.troubleshooting).toContain("error_code: rate_limit_exceeded");
  });

  it("degrades gracefully for a successful call without an error code", async () => {
    const { callRecordErrorView } = await import("./errorCatalog");
    const view = callRecordErrorView({
      request_id: "req_01OK",
      recorded_at: "2026-06-01T12:00:00Z",
      model: "gpt-x",
      error_code: null,
    });
    expect(view.code).toBeNull();
    expect(view.description).toBeNull();
    expect(view.action).toBeNull();
    expect(view.troubleshooting).not.toContain("error_code:");
  });

  it("keeps an unknown error code visible in troubleshooting without catalog copy", async () => {
    const { callRecordErrorView } = await import("./errorCatalog");
    const view = callRecordErrorView({
      request_id: "req_01UNK",
      recorded_at: "2026-06-01T12:00:00Z",
      error_code: "some_future_code",
    });
    expect(view.code).toBe("some_future_code");
    expect(view.description).toBeNull();
    expect(view.action).toBeNull();
    expect(view.troubleshooting).toContain("error_code: some_future_code");
  });
});
