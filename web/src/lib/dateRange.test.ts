import { describe, expect, it } from "vitest";
import { parseZonedDateTime } from "@internationalized/date";
import {
  isoToPickerRange,
  pickerRangeToIso,
  pickerValueToIso,
} from "./dateRange";

describe("date range helpers (URL UTC strings ↔ picker ZonedDateTime)", () => {
  it("round-trips UTC from/to through the local-zone picker range", () => {
    const range = isoToPickerRange("2026-06-01T00:00:00Z", "2026-06-02T12:30:00Z");
    expect(range).not.toBeNull();
    expect(range?.start.timeZone).toBeTruthy();
    expect(pickerRangeToIso(range)).toEqual({
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T12:30:00Z",
    });
  });

  it("returns null for missing or invalid bounds", () => {
    expect(isoToPickerRange("", "2026-06-02T00:00:00Z")).toBeNull();
    expect(isoToPickerRange("2026-06-01T00:00:00Z", "")).toBeNull();
    expect(isoToPickerRange("nope", "2026-06-02T00:00:00Z")).toBeNull();
    expect(pickerRangeToIso(null)).toEqual({ from: "", to: "" });
  });

  it("converts a zoned picker value to its UTC instant", () => {
    const value = parseZonedDateTime("2026-06-01T20:34:00[Asia/Shanghai]");
    expect(pickerValueToIso(value)).toBe("2026-06-01T12:34:00Z");
    expect(pickerValueToIso(null)).toBe("");
  });
});
