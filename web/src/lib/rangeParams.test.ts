import { describe, expect, it } from "vitest";
import {
  isRfc3339Utc,
  resolveLogsRange,
  resolvePersonalRange,
  resolveUsageRange,
  validateDateRange,
  validatePersonalCustomRange,
} from "./rangeParams";

const NOW = new Date("2026-06-15T12:00:00Z");

describe("isRfc3339Utc", () => {
  it("accepts UTC instants with optional fractional seconds and rejects other forms", () => {
    expect(isRfc3339Utc("2026-06-15T12:00:00Z")).toBe(true);
    expect(isRfc3339Utc("2026-06-15T12:00:00.123Z")).toBe(true);
    expect(isRfc3339Utc("2026-06-15T12:00:00+08:00")).toBe(false);
    expect(isRfc3339Utc("2026-06-15")).toBe(false);
    expect(isRfc3339Utc("not-a-date")).toBe(false);
  });
});

describe("resolveUsageRange", () => {
  it("resolves a preset to bounds and falls back to 7d", () => {
    expect(resolveUsageRange("7d", "", "", NOW)).toEqual({
      range: "7d",
      from: "2026-06-08T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
    expect(resolveUsageRange("bogus", "", "", NOW).range).toBe("7d");
    expect(resolveUsageRange(undefined, undefined, undefined, NOW).range).toBe("7d");
  });

  it("keeps a valid custom range and falls back when invalid", () => {
    const custom = resolveUsageRange(
      "custom",
      "2026-06-01T00:00:00Z",
      "2026-06-02T00:00:00Z",
      NOW,
    );
    expect(custom).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
    });
    expect(resolveUsageRange("custom", "", "", NOW).range).toBe("7d");
    expect(resolveUsageRange("custom", "2026-06-02T00:00:00Z", "2026-06-01T00:00:00Z", NOW).range).toBe("7d");
  });
});

describe("resolveLogsRange", () => {
  it("defaults to 24h and treats legacy from/to as custom", () => {
    expect(resolveLogsRange("", "", "", NOW)).toEqual({
      range: "24h",
      from: "2026-06-14T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
    expect(resolveLogsRange("", "2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", NOW)).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
    });
    expect(resolveLogsRange("bogus", "", "", NOW).range).toBe("24h");
  });
});

describe("resolvePersonalRange", () => {
  const todayFrom = "2026-06-14T16:00:00Z"; // 2026-06-15 00:00 Asia/Shanghai

  it("defaults to today with midnight bounds and hour granularity", () => {
    expect(resolvePersonalRange("", "", "", "", NOW)).toEqual({
      range: "today",
      from: todayFrom,
      to: "2026-06-15T12:00:00Z",
      granularity: "hour",
    });
  });

  it("uses day granularity for multi-day presets and honours explicit granularity", () => {
    const week = resolvePersonalRange("7d", "", "", "", NOW);
    expect(week.range).toBe("7d");
    expect(week.granularity).toBe("day");
    expect(week.from).toBe("2026-06-08T12:00:00Z");
    expect(resolvePersonalRange("7d", "", "", "hour", NOW).granularity).toBe("hour");
    expect(resolvePersonalRange("today", "", "", "day", NOW).granularity).toBe("day");
  });

  it("falls back to today for invalid or out-of-window custom ranges", () => {
    expect(
      resolvePersonalRange("custom", "2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", "", NOW),
    ).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
      granularity: "day",
    });
    expect(resolvePersonalRange("custom", "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z", "", NOW)).toEqual({
      range: "today",
      from: todayFrom,
      to: "2026-06-15T12:00:00Z",
      granularity: "hour",
    });
  });
});

describe("custom range validation", () => {
  it("validateDateRange reports missing, reversed and too-long ranges", () => {
    expect(validateDateRange("2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z")).toBeNull();
    expect(validateDateRange("", "2026-06-02T00:00:00Z")).toBe("请输入有效的自定义时间范围");
    expect(validateDateRange("2026-06-02T00:00:00Z", "2026-06-01T00:00:00Z")).toBe("开始时间必须早于结束时间");
    expect(validateDateRange("2024-01-01T00:00:00Z", "2026-06-01T00:00:00Z", { maxDays: 366 })).toBe(
      "时间范围最长为 366 天",
    );
  });

  it("validatePersonalCustomRange enforces the 30-day look-back and span", () => {
    expect(validatePersonalCustomRange("2026-06-01T00:00:00Z", "2026-06-10T00:00:00Z", NOW)).toBeNull();
    expect(validatePersonalCustomRange("2026-01-01T00:00:00Z", "2026-01-10T00:00:00Z", NOW)).toBe(
      "最多可查过去 30 天",
    );
  });
});
