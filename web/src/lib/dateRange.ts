/**
 * Conversions between the UTC RFC 3339 strings carried in the URL / sent to
 * the API and the `ZonedDateTime` range values used by the HeroUI
 * `DateRangePicker` (docs/architecture/console-ia.md §7「列表交互约定」:
 * minute granularity, 24-hour clock, hidden time zone).
 */
import {
  getLocalTimeZone,
  parseAbsoluteToLocal,
  type DateValue,
  type ZonedDateTime,
} from "@internationalized/date";

export type PickerRange = { start: ZonedDateTime; end: ZonedDateTime } | null;

/** Parses UTC `from`/`to` into a local-zone range, or null when incomplete/invalid. */
export function isoToPickerRange(from: string, to: string): PickerRange {
  if (!from || !to) return null;
  const start = safeParse(from);
  const end = safeParse(to);
  if (!start || !end) return null;
  return { start, end };
}

function safeParse(iso: string): ZonedDateTime | null {
  try {
    // parseAbsoluteToLocal converts an absolute instant to the browser zone.
    const parsed = parseAbsoluteToLocal(iso);
    if (Number.isNaN(parsed.toDate().getTime())) return null;
    return parsed;
  } catch {
    return null;
  }
}

/** Parses a single UTC RFC 3339 timestamp into a local-zone picker value, or null. */
export function isoToPickerValue(iso: string): ZonedDateTime | null {
  if (!iso) return null;
  return safeParse(iso);
}

/**
 * Formats a picker date/time as an RFC 3339 UTC string (seconds precision).
 * ZonedDateTime (the picker's minute-granularity values) converts without a
 * zone argument; plain dates fall back to the local zone.
 */
export function pickerValueToIso(value: DateValue | null | undefined): string {
  if (!value) return "";
  const date = "timeZone" in value ? value.toDate() : value.toDate(getLocalTimeZone());
  if (Number.isNaN(date.getTime())) return "";
  return date.toISOString().replace(/\.\d{3}Z$/, "Z");
}
