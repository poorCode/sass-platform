/**
 * URL time-range resolution for the console list pages (`/usage`, `/logs`,
 * `/personal`; console-ia §5.3, §5.4, §5.9): raw `?range=&from=&to=` (and
 * `?granularity=` for personal) values in, effective RFC 3339 UTC bounds out,
 * with each surface's defaults, fallbacks and custom-range rules behind one
 * interface. No React or Next.js imports so Vitest covers it directly.
 */
import { buildQueryString } from "./query";

export type UsageRange = "24h" | "7d" | "30d" | "90d" | "custom";
export type LogsRange = "24h" | "7d" | "30d" | "custom";
export type PersonalUsageRange = "today" | "7d" | "14d" | "30d" | "custom";
export type PersonalUsagePreset = Exclude<PersonalUsageRange, "custom">;
export type PersonalGranularity = "hour" | "day";

/** Maximum look-back window of GET /personal/usage (30 days). */
export const PERSONAL_MAX_RANGE_DAYS = 30;

/**
 * Grace allowed on the 「最多可查过去 30 天」 lower bound: switching to 自定义
 * seeds the picker from the current preset's bounds (e.g. 近 30 天 = now−30d),
 * and the Server Component parses the URL a moment later, so an exact `now−30d`
 * start must still validate.
 */
export const PERSONAL_CUSTOM_START_TOLERANCE_MS = 60_000;

/** Display timezone shared with format.ts (Asia/Shanghai, UTC+8, no DST). */
const DISPLAY_TIME_ZONE = "Asia/Shanghai";

const HOUR_MS = 60 * 60 * 1000;
const DAY_MS = 24 * HOUR_MS;

/** Formats an RFC 3339 instant without milliseconds (e.g. `2026-12-27T10:17:26Z`). */
export function toRfc3339(date: Date): string {
  return date.toISOString().replace(/\.\d{3}Z$/, "Z");
}

/** Whether value is an RFC 3339 UTC timestamp (`Z` suffix, parseable). */
export function isRfc3339Utc(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$/.test(value)) return false;
  return !Number.isNaN(new Date(value).getTime());
}

/**
 * Validates a custom date range (UTC RFC 3339 bounds): both bounds present
 * and parseable, `from < to`, and — when `maxDays` is set — the span is at
 * most `maxDays` days. Returns a Chinese error message, or null when valid.
 */
export function validateDateRange(
  from: string,
  to: string,
  opts: { maxDays?: number } = {},
): string | null {
  if (!from || !to) return "请输入有效的自定义时间范围";
  const start = new Date(from);
  const end = new Date(to);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
    return "请输入有效的自定义时间范围";
  }
  if (start >= end) return "开始时间必须早于结束时间";
  if (opts.maxDays && end.getTime() - start.getTime() > opts.maxDays * DAY_MS) {
    return `时间范围最长为 ${opts.maxDays} 天`;
  }
  return null;
}

/** Validates custom UTC bounds (`from < to`); null when missing or invalid. */
function customBounds(
  from: string | null | undefined,
  to: string | null | undefined,
): { from: string; to: string } | null {
  if (from && to && isRfc3339Utc(from) && isRfc3339Utc(to) && new Date(from) < new Date(to)) {
    return { from, to };
  }
  return null;
}

/** Preset range → RFC 3339 UTC bounds ending at now. */
function presetBounds(hours: number, now: Date): { from: string; to: string } {
  return { from: toRfc3339(new Date(now.getTime() - hours * HOUR_MS)), to: toRfc3339(now) };
}

const USAGE_RANGE_HOURS: Record<Exclude<UsageRange, "custom">, number> = {
  "24h": 24,
  "7d": 7 * 24,
  "30d": 30 * 24,
  "90d": 90 * 24,
};

/** Effective range + bounds of the `/usage` query. */
export type ResolvedRange<R extends string> = { range: R; from: string; to: string };

/**
 * Resolves the `/usage` `?range=`/`?from=`/`?to=` values into the effective
 * range and its RFC 3339 UTC bounds: unknown values fall back to 7d; `custom`
 * requires valid UTC bounds with `from < to`, otherwise it also falls back to
 * 7d.
 */
export function resolveUsageRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
  now: Date = new Date(),
): ResolvedRange<UsageRange> {
  if (range === "custom") {
    const bounds = customBounds(from, to);
    return bounds ? { range: "custom", ...bounds } : { range: "7d", ...presetBounds(USAGE_RANGE_HOURS["7d"], now) };
  }
  const preset: Exclude<UsageRange, "custom"> =
    range === "24h" || range === "30d" || range === "90d" || range === "7d" ? range : "7d";
  return { range: preset, ...presetBounds(USAGE_RANGE_HOURS[preset], now) };
}

const LOGS_RANGE_HOURS: Record<Exclude<LogsRange, "custom">, number> = {
  "24h": 24,
  "7d": 7 * 24,
  "30d": 30 * 24,
};

/**
 * Resolves the `/logs` `?range=`/`?from=`/`?to=` values into the effective
 * range and its RFC 3339 UTC bounds. With no `range`, a legacy link carrying
 * valid `from`/`to` is treated as `custom`; otherwise the default is `24h`
 * (matching the API default window). `custom` without valid bounds falls back
 * to `24h`.
 */
export function resolveLogsRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
  now: Date = new Date(),
): ResolvedRange<LogsRange> {
  if (range === "custom") {
    const bounds = customBounds(from, to);
    return bounds ? { range: "custom", ...bounds } : { range: "24h", ...presetBounds(LOGS_RANGE_HOURS["24h"], now) };
  }
  if (range === "24h" || range === "7d" || range === "30d") {
    return { range, ...presetBounds(LOGS_RANGE_HOURS[range], now) };
  }
  const bounds = customBounds(from, to);
  return bounds ? { range: "custom", ...bounds } : { range: "24h", ...presetBounds(LOGS_RANGE_HOURS["24h"], now) };
}

/**
 * Midnight of the browser's local day (Asia/Shanghai for the console), as a
 * UTC instant. Used for the「今天」preset: [local midnight, now].
 */
export function localDayStart(now: Date): Date {
  const parts = new Intl.DateTimeFormat("en-CA", {
    timeZone: DISPLAY_TIME_ZONE,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).formatToParts(now);
  const get = (type: string) => parts.find((p) => p.type === type)?.value ?? "0";
  // Midnight in Asia/Shanghai (UTC+8) = previous day 16:00 UTC.
  const y = Number(get("year"));
  const m = Number(get("month"));
  const d = Number(get("day"));
  return new Date(Date.UTC(y, m - 1, d, 0, 0, 0) - 8 * HOUR_MS);
}

/** Preset range → RFC 3339 UTC bounds for the personal usage section. */
export function personalRangeBounds(
  range: PersonalUsagePreset,
  now: Date = new Date(),
): { from: string; to: string } {
  const to = toRfc3339(now);
  if (range === "today") {
    return { from: toRfc3339(localDayStart(now)), to };
  }
  const days: Record<Exclude<PersonalUsagePreset, "today">, number> = {
    "7d": 7,
    "14d": 14,
    "30d": 30,
  };
  return { from: toRfc3339(new Date(now.getTime() - days[range] * DAY_MS)), to };
}

/**
 * Validates a custom UTC range against the personal-usage rules: both bounds
 * present and parseable, `from < to`, within the last 30 days (1-minute grace
 * for preset-seeded bounds), and at most 30 days long. Returns a Chinese error
 * message, or null when valid.
 */
export function validatePersonalCustomRange(
  from: string,
  to: string,
  now: Date = new Date(),
): string | null {
  if (!from || !to || !isRfc3339Utc(from) || !isRfc3339Utc(to)) {
    return "请输入有效的自定义时间范围";
  }
  const start = new Date(from);
  const end = new Date(to);
  if (start >= end) return "开始时间必须早于结束时间";
  const earliest = now.getTime() - PERSONAL_MAX_RANGE_DAYS * DAY_MS - PERSONAL_CUSTOM_START_TOLERANCE_MS;
  if (start.getTime() < earliest) return "最多可查过去 30 天";
  if (end.getTime() - start.getTime() > PERSONAL_MAX_RANGE_DAYS * DAY_MS) {
    return "最多可查过去 30 天";
  }
  return null;
}

/** Default granularity: hour for the「今天」view, day for multi-day ranges. */
export function defaultPersonalGranularity(range: PersonalUsageRange): PersonalGranularity {
  return range === "today" ? "hour" : "day";
}

/** Everything the `/personal` page needs from its range/granularity query. */
export type ResolvedPersonalRange = ResolvedRange<PersonalUsageRange> & {
  granularity: PersonalGranularity;
};

/**
 * Resolves the `/personal` `?range=&from=&to=&granularity=` values in one
 * step: unknown values and invalid/out-of-window custom bounds fall back to
 * the default「今天」; an explicit `granularity=hour|day` wins, otherwise the
 * range default applies (hour for 今天, day otherwise).
 */
export function resolvePersonalRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
  rawGranularity: string | null | undefined,
  now: Date = new Date(),
): ResolvedPersonalRange {
  let resolved: ResolvedRange<PersonalUsageRange>;
  if (range === "custom") {
    resolved =
      from && to && validatePersonalCustomRange(from, to, now) === null
        ? { range: "custom", from, to }
        : { range: "today", ...personalRangeBounds("today", now) };
  } else {
    const preset: PersonalUsagePreset =
      range === "today" || range === "7d" || range === "14d" || range === "30d" ? range : "today";
    resolved = { range: preset, ...personalRangeBounds(preset, now) };
  }
  const granularity: PersonalGranularity =
    rawGranularity === "hour" || rawGranularity === "day"
      ? rawGranularity
      : defaultPersonalGranularity(resolved.range);
  return { ...resolved, granularity };
}

export type PersonalUsageApiInput = {
  granularity: PersonalGranularity;
  from: string;
  to: string;
  model?: string;
};

/** GET /console/api/personal/usage query string (no leading `?`). */

/** GET /console/api/personal/usage query string (no leading `?`). */
export function buildPersonalUsageApiQuery(input: PersonalUsageApiInput): string {
  return buildQueryString({
    granularity: input.granularity,
    from: input.from,
    to: input.to,
    model: input.model?.trim() ?? "",
  });
}
