// T-WEB-01: Vitest pure-logic tests for the console (formatters/query/model).
import { describe, expect, it } from "vitest";
import {
  formatDate,
  formatDuration,
  formatMoney,
  formatMultiplier,
  formatPercent,
  formatPt,
  formatRole,
  formatTime,
  formatTokens,
} from "./format";

describe("formatTokens", () => {
  it("groups thousands with commas", () => {
    expect(formatTokens(0)).toBe("0");
    expect(formatTokens(999)).toBe("999");
    expect(formatTokens(1000)).toBe("1,000");
    expect(formatTokens(1234567)).toBe("1,234,567");
  });

  it("handles negative values, decimals and non-finite input", () => {
    expect(formatTokens(-1234)).toBe("-1,234");
    expect(formatTokens(1500.6)).toBe("1,501");
    expect(formatTokens(Number.NaN)).toBe("—");
    expect(formatTokens(Number.POSITIVE_INFINITY)).toBe("—");
  });
});

describe("formatTime / formatDate", () => {
  it("renders RFC 3339 timestamps in Asia/Shanghai by default", () => {
    expect(formatTime("2026-01-02T03:04:05Z")).toBe("2026-01-02 11:04:05");
    expect(formatTime("2026-01-02T20:04:05.123Z")).toBe("2026-01-03 04:04:05");
    expect(formatTime(new Date("2026-06-01T16:00:00Z"))).toBe("2026-06-02 00:00:00");
  });

  it("formats dates as YYYY-MM-DD", () => {
    expect(formatDate("2026-01-02T03:04:05Z")).toBe("2026-01-02");
    expect(formatDate("2026-01-02T20:04:05Z")).toBe("2026-01-03");
    expect(formatDate(new Date("2026-06-01T16:00:00Z"))).toBe("2026-06-02");
  });

  it("falls back to an em dash for missing or invalid values", () => {
    expect(formatTime(null)).toBe("—");
    expect(formatTime(undefined)).toBe("—");
    expect(formatTime("")).toBe("—");
    expect(formatTime("not-a-date")).toBe("—");
    expect(formatDate("not-a-date")).toBe("—");
  });
});

describe("formatDuration", () => {
  it("formats milliseconds under one second", () => {
    expect(formatDuration(0)).toBe("0ms");
    expect(formatDuration(12)).toBe("12ms");
    expect(formatDuration(999.4)).toBe("999ms");
  });

  it("formats seconds with up to two decimals", () => {
    expect(formatDuration(1000)).toBe("1s");
    expect(formatDuration(1500)).toBe("1.5s");
    expect(formatDuration(12345)).toBe("12.35s");
    expect(formatDuration(59999)).toBe("60s");
  });

  it("formats minutes and seconds beyond one minute", () => {
    expect(formatDuration(60000)).toBe("1m 0s");
    expect(formatDuration(75400)).toBe("1m 15s");
    expect(formatDuration(119999)).toBe("2m 0s");
  });

  it("falls back to an em dash for missing or invalid values", () => {
    expect(formatDuration(null)).toBe("—");
    expect(formatDuration(undefined)).toBe("—");
    expect(formatDuration(-1)).toBe("—");
    expect(formatDuration(Number.NaN)).toBe("—");
  });
});

describe("formatMoney", () => {
  it("formats integer micro-units as US dollars (1 USD = 1,000,000 micro-units)", () => {
    expect(formatMoney(0)).toBe("$0.00");
    expect(formatMoney(1_000_000)).toBe("$1.00");
    expect(formatMoney(2_500_000)).toBe("$2.50");
    expect(formatMoney(250_000)).toBe("$0.25");
    expect(formatMoney(123_456_789)).toBe("$123.46");
  });

  it("keeps up to six decimals for sub-cent amounts", () => {
    expect(formatMoney(2_500)).toBe("$0.0025");
    expect(formatMoney(1)).toBe("$0.000001");
    expect(formatMoney(100_000)).toBe("$0.10");
  });

  it("formats negative amounts and rejects invalid input", () => {
    expect(formatMoney(-1_500_000)).toBe("-$1.50");
    expect(formatMoney(Number.NaN)).toBe("—");
    expect(formatMoney(null)).toBe("—");
  });
});

describe("formatPercent", () => {
  it("formats ratios as percentages with one decimal by default", () => {
    expect(formatPercent(0)).toBe("0.0%");
    expect(formatPercent(0.01234)).toBe("1.2%");
    expect(formatPercent(0.125, 2)).toBe("12.50%");
    expect(formatPercent(1)).toBe("100.0%");
    expect(formatPercent(Number.NaN)).toBe("—");
  });
});

describe("formatRole", () => {
  it("maps the four organization roles to Chinese labels", () => {
    expect(formatRole("owner")).toBe("所有者");
    expect(formatRole("admin")).toBe("管理员");
    expect(formatRole("developer")).toBe("开发者");
    expect(formatRole("viewer")).toBe("查看者");
  });

  it("falls back to the raw value for unknown roles", () => {
    expect(formatRole("custom")).toBe("custom");
    expect(formatRole("")).toBe("—");
  });
});

describe("formatPt / formatMultiplier (pt budget)", () => {
  it("formats integer micro-pt as pt with 2 to 6 decimals", () => {
    expect(formatPt(0)).toBe("0.00");
    expect(formatPt(1_000_000)).toBe("1.00");
    expect(formatPt(1_500_000)).toBe("1.50");
    expect(formatPt(250_000)).toBe("0.25");
    expect(formatPt(375_000)).toBe("0.375");
    expect(formatPt(1_234_567)).toBe("1.234567");
    expect(formatPt(12_345)).toBe("0.012345");
    expect(formatPt(123_456_789_000)).toBe("123,456.789");
    expect(formatPt(-1_500_000)).toBe("-1.50");
    expect(formatPt(Number.NaN)).toBe("—");
    expect(formatPt(null)).toBe("—");
  });

  it("formats an integer micro-unit multiplier as a 6-decimal number", () => {
    expect(formatMultiplier(1_000_000)).toBe("1.000000");
    expect(formatMultiplier(0)).toBe("0.000000");
    expect(formatMultiplier(1_500_000)).toBe("1.500000");
    expect(formatMultiplier(375_000)).toBe("0.375000");
    expect(formatMultiplier(2_500_000)).toBe("2.500000");
    expect(formatMultiplier(Number.NaN)).toBe("—");
    expect(formatMultiplier(null)).toBe("—");
  });
});
