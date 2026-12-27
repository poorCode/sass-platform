/**
 * Pure helpers for the `/personal` 用量与花费 section (docs/architecture/
 * console-ia.md §5.9, docs/api/console-api.md §2.11): range presets and query
 * builders, display formatting (pt / share / cache hit rate), chart series
 * building with zero-filled buckets, and the month KPI row. No React or Next
 * imports so Vitest covers it directly (T-PQ-10 Web).
 */
import { buildQueryString } from "./query";
import type {
  PersonalQuotaResp,
  PersonalUsageBucket,
  PersonalUsageModelRow,
} from "./consoleTypes";

/** Maximum look-back window of GET /personal/usage (30 days). */
export const PERSONAL_MAX_RANGE_DAYS = 30;

/** Range presets shown in the 用量与花费 header (「今天」 is the default). */
export const PERSONAL_USAGE_RANGES = [
  { value: "today", label: "今天" },
  { value: "7d", label: "近 7 天" },
  { value: "14d", label: "近 14 天" },
  { value: "30d", label: "近 30 天" },
  { value: "custom", label: "自定义" },
] as const;
export type PersonalUsageRange = (typeof PERSONAL_USAGE_RANGES)[number]["value"];
export type PersonalUsagePreset = Exclude<PersonalUsageRange, "custom">;
export type PersonalGranularity = "hour" | "day";

/** Display timezone shared with format.ts (Asia/Shanghai, UTC+8, no DST). */
const DISPLAY_TIME_ZONE = "Asia/Shanghai";

/**
 * Chart palette for the per-model series (matched to the 「按模型细分」 row
 * dots). `--chart-*` tokens from globals.css plus stable fallbacks so more
 * than five models still get distinct colors.
 */
export const PERSONAL_MODEL_COLORS = [
  "#005fce",
  "#0485f7",
  "#42acff",
  "#0f9d7a",
  "#d97706",
  "#de4f86",
  "#8f6fe0",
  "#64748b",
] as const;

/** Stable chart/dot color for a model at position `index`. */
export function personalModelColor(index: number): string {
  const i = ((Math.trunc(index) % PERSONAL_MODEL_COLORS.length) + PERSONAL_MODEL_COLORS.length) %
    PERSONAL_MODEL_COLORS.length;
  return PERSONAL_MODEL_COLORS[i];
}

/** Formats an RFC 3339 instant without milliseconds (e.g. `2026-12-27T10:17:26Z`). */
function toRfc3339(date: Date): string {
  return date.toISOString().replace(/\.\d{3}Z$/, "Z");
}

function isRfc3339Utc(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$/.test(value)) return false;
  return !Number.isNaN(new Date(value).getTime());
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
  return new Date(Date.UTC(y, m - 1, d, 0, 0, 0) - 8 * 60 * 60 * 1000);
}

/** Converts a preset range to its RFC 3339 UTC `{from, to}` bounds. */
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
  const from = new Date(now.getTime() - days[range] * 24 * 60 * 60 * 1000);
  return { from: toRfc3339(from), to };
}

/**
 * Grace allowed on the 「最多可查过去 30 天」 lower bound: switching to 自定义
 * seeds the picker from the current preset's bounds (e.g. 近 30 天 = now−30d),
 * and the Server Component parses the URL a moment later, so an exact `now−30d`
 * start must still validate.
 */
export const PERSONAL_CUSTOM_START_TOLERANCE_MS = 60_000;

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
  const earliest =
    now.getTime() - PERSONAL_MAX_RANGE_DAYS * 24 * 60 * 60 * 1000 - PERSONAL_CUSTOM_START_TOLERANCE_MS;
  if (start.getTime() < earliest) return "最多可查过去 30 天";
  if (end.getTime() - start.getTime() > PERSONAL_MAX_RANGE_DAYS * 24 * 60 * 60 * 1000) {
    return "最多可查过去 30 天";
  }
  return null;
}

export type ParsedPersonalUsageRange = {
  range: PersonalUsageRange;
  from?: string;
  to?: string;
};

/**
 * Resolves the `?range=`/`?from=`/`?to=` URL values. Unknown values and
 * invalid/out-of-window custom bounds fall back to the default「今天」.
 */
export function parsePersonalUsageRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
  now: Date = new Date(),
): ParsedPersonalUsageRange {
  if (range === "custom") {
    if (from && to && validatePersonalCustomRange(from, to, now) === null) {
      return { range: "custom", from, to };
    }
    return { range: "today" };
  }
  if (range === "today" || range === "7d" || range === "14d" || range === "30d") {
    return { range };
  }
  return { range: "today" };
}

/** Default granularity: hour for the「今天」view, day for multi-day ranges. */
export function defaultPersonalGranularity(range: PersonalUsageRange): PersonalGranularity {
  return range === "today" ? "hour" : "day";
}

/** Parses `?granularity=`: explicit hour/day wins, else the range default. */
export function parsePersonalGranularity(
  raw: string | null | undefined,
  range: PersonalUsageRange,
): PersonalGranularity {
  if (raw === "hour" || raw === "day") return raw;
  return defaultPersonalGranularity(range);
}

export type PersonalUsageApiInput = {
  granularity: PersonalGranularity;
  from: string;
  to: string;
  model?: string;
};

/** GET /console/api/personal/usage query string (no leading `?`). */
export function buildPersonalUsageApiQuery(input: PersonalUsageApiInput): string {
  return buildQueryString({
    granularity: input.granularity,
    from: input.from,
    to: input.to,
    model: input.model?.trim() ?? "",
  });
}

/** GET /console/api/personal/usage path + query. */
export function buildPersonalUsageApiPath(input: PersonalUsageApiInput): string {
  return `/personal/usage?${buildPersonalUsageApiQuery(input)}`;
}

export type PersonalPageHrefInput = {
  range: PersonalUsageRange;
  granularity?: PersonalGranularity | "";
  from?: string;
  to?: string;
  model?: string;
};

export type PersonalPageQuery = PersonalPageHrefInput & {
  /** Quota-request history cursor (`?rcursor=`). */
  rcursor?: string;
};

/**
 * `/personal` URL for a range/granularity/model selection plus an optional
 * quota-request history cursor, omitting the defaults (range=today,
 * granularity=hour for today / day otherwise) so clean links stay short and
 * shareable.
 */
export function buildPersonalPageHref(input: PersonalPageQuery): string {
  const defaultGranularity = defaultPersonalGranularity(input.range);
  const isCustom = input.range === "custom";
  const granularity =
    input.granularity && input.granularity !== defaultGranularity ? input.granularity : "";
  const query = buildQueryString({
    range: input.range === "today" ? "" : input.range,
    from: isCustom ? (input.from ?? "") : "",
    to: isCustom ? (input.to ?? "") : "",
    granularity,
    model: input.model?.trim() ?? "",
    rcursor: input.rcursor ?? "",
  });
  return query ? `/personal?${query}` : "/personal";
}

/**
 * Href for the 「我的申请」 history pagination: sets or clears `rcursor`
 * while preserving every other `/personal` query parameter (range/from/to/
 * granularity/model) so turning the page never drops the usage filters.
 * `current` is the page's query state; `rcursor: ""` returns to page 1.
 */
export function personalQuotaRequestPageHref(
  current: PersonalPageHrefInput,
  rcursor: string | null | undefined,
): string {
  return buildPersonalPageHref({ ...current, rcursor: rcursor ?? "" });
}

/** Formats micro-pt with the `pt` unit: `200.01 pt`, `0.00 pt` (— when invalid). */
export function formatPersonalPt(microPt: number | null | undefined): string {
  if (microPt === null || microPt === undefined || !Number.isFinite(microPt)) return "—";
  const negative = microPt < 0;
  const abs = Math.abs(Math.round(microPt));
  const whole = Math.floor(abs / 1_000_000);
  let frac = (abs % 1_000_000).toString().padStart(6, "0").replace(/0+$/, "");
  if (frac.length < 2) frac = frac.padEnd(2, "0");
  const wholeStr = whole.toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return `${negative ? "-" : ""}${wholeStr}.${frac} pt`;
}

/** Formats a 0..1 cache hit rate as `95.5%`; null (0 denominator) → `—`. */
export function formatCacheHitRate(rate: number | null | undefined): string {
  if (rate === null || rate === undefined || !Number.isFinite(rate)) return "—";
  return `${(rate * 100).toFixed(1)}%`;
}

/** Formats a 0..1 share as `58.1%`. */
export function formatShare(share: number | null | undefined): string {
  if (share === null || share === undefined || !Number.isFinite(share)) return "—";
  return `${(share * 100).toFixed(1)}%`;
}

function formatIntCount(value: number): string {
  if (!Number.isFinite(value)) return "—";
  return Math.round(value).toLocaleString("en-US");
}

export type PersonalMonthKpis = {
  requestsText: string;
  tokensText: string;
  ptText: string;
  coveredModelsText: string;
  sinceText: string;
};

/** Builds the 「本月 KPI」 row values from the current Quota Period (`GET /personal/quota`). */
export function buildPersonalMonthKpis(
  quota: Pick<PersonalQuotaResp, "period_start" | "month">,
): PersonalMonthKpis {
  const start = quota.period_start ? quota.period_start.slice(0, 10) : "—";
  return {
    requestsText: formatIntCount(quota.month.requests),
    tokensText: formatIntCount(quota.month.total_tokens),
    ptText: formatPersonalPt(quota.month.pt_micro),
    coveredModelsText: `${formatIntCount(quota.month.covered_models)} 个`,
    sinceText: `自 ${start} 起累计`,
  };
}

/**
 * Axis label for a bucket start in the display timezone (Asia/Shanghai):
 * hour buckets show `HH:00` (prefixed `MM-DD HH:00` when the range spans
 * several days), day buckets show `MM-DD`.
 */
export function personalBucketAxisLabel(
  bucketStart: string,
  granularity: PersonalGranularity,
  withDate = false,
): string {
  const date = new Date(bucketStart);
  if (Number.isNaN(date.getTime())) return bucketStart;
  const shifted = new Date(date.getTime() + 8 * 60 * 60 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  const month = pad(shifted.getUTCMonth() + 1);
  const day = pad(shifted.getUTCDate());
  const hour = pad(shifted.getUTCHours());
  if (granularity === "hour") {
    return withDate ? `${month}-${day} ${hour}:00` : `${hour}:00`;
  }
  return `${month}-${day}`;
}

/**
 * Fills missing buckets with zero rows between the range bounds so charts show
 * continuous time. Hour buckets align to UTC hours, day buckets to UTC days,
 * matching the API. Returns the existing buckets untouched when the range
 * contains no aligned bucket.
 */
export function fillPersonalBuckets(
  buckets: readonly PersonalUsageBucket[],
  from: string,
  to: string,
  granularity: PersonalGranularity,
): PersonalUsageBucket[] {
  const startMs = new Date(from).getTime();
  const endMs = new Date(to).getTime();
  if (Number.isNaN(startMs) || Number.isNaN(endMs) || startMs >= endMs) {
    return [...buckets];
  }
  const byStart = new Map(buckets.map((b) => [new Date(b.bucket_start).getTime(), b]));
  const step = granularity === "hour" ? 60 * 60 * 1000 : 24 * 60 * 60 * 1000;
  // Round the start up to the next aligned UTC bucket.
  const first = Math.ceil(startMs / step) * step;
  const out: PersonalUsageBucket[] = [];
  for (let t = first; t < endMs; t += step) {
    const existing = byStart.get(t);
    out.push(
      existing ?? {
        bucket_start: toRfc3339(new Date(t)),
        requests: 0,
        total_tokens: 0,
        pt_micro: 0,
        models: [],
      },
    );
  }
  return out.length > 0 ? out : [...buckets];
}

/** Title of a 用量与花费 chart card, e.g. `今日花费（按小时）`. */
export function personalChartTitle(
  metric: "pt" | "tokens",
  range: PersonalUsageRange,
  granularity: PersonalGranularity,
): string {
  const noun = metric === "pt" ? "花费" : " Tokens";
  const unit = granularity === "hour" ? "按小时" : "按天";
  return range === "today" ? `今日${noun}（${unit}）` : `${noun.trim()}（${unit}）`;
}

export type PersonalChartSeries = {
  key: string;
  name: string;
  color: string;
};

export type PersonalChartLegendItem = {
  id: string;
  label: string;
  color: string;
};

export type PersonalChart = {
  data: Record<string, string | number>[];
  series: PersonalChartSeries[];
  legend: PersonalChartLegendItem[];
  max: number;
  withDate: boolean;
};

export type BuildPersonalChartInput = {
  buckets: readonly PersonalUsageBucket[];
  metric: "pt" | "tokens";
  mode: "total" | "model";
  granularity: PersonalGranularity;
  /** Prefix hour labels with `MM-DD` when the range spans several days. */
  withDate: boolean;
  /** Restricts / orders the per-model series (model ids from by_model). */
  modelOrder?: readonly string[];
};

function metricValue(model: { pt_micro: number; total_tokens: number }, metric: "pt" | "tokens"): number {
  return metric === "pt" ? model.pt_micro : model.total_tokens;
}

/**
 * Builds chart data for the 「总量 / 按模型」 toggle: `total` is a single
 * series (`total` key), `model` one series per model keyed by `model_id`
 * (missing buckets/models contribute 0). `max` is the largest value across
 * all rows (for tick calculation).
 */
export function buildPersonalChart(input: BuildPersonalChartInput): PersonalChart {
  const { buckets, metric, mode, granularity, withDate } = input;
  const labels = buckets.map((b) => personalBucketAxisLabel(b.bucket_start, granularity, withDate));
  if (buckets.length === 0) {
    return { data: [], series: [], legend: [], max: 0, withDate };
  }

  if (mode === "total") {
    const name = metric === "pt" ? "花费" : "Tokens";
    const color = personalModelColor(0);
    const data = buckets.map((b, i) => ({
      label: labels[i],
      total: metric === "pt" ? b.pt_micro : b.total_tokens,
    }));
    const max = data.reduce((acc, row) => Math.max(acc, row.total), 0);
    return {
      data,
      series: [{ key: "total", name, color }],
      legend: [{ id: "total", label: name, color }],
      max,
      withDate,
    };
  }

  // Per-model series: collect ids in the requested order, then any remaining
  // ids by descending total value of the metric.
  const totals = new Map<string, number>();
  const names = new Map<string, string>();
  for (const b of buckets) {
    for (const m of b.models) {
      totals.set(m.model_id, (totals.get(m.model_id) ?? 0) + metricValue(m, metric));
      if (!names.has(m.model_id)) names.set(m.model_id, m.model_name || m.model_id);
    }
  }
  const order: string[] = [];
  for (const id of input.modelOrder ?? []) {
    if (totals.has(id) && !order.includes(id)) order.push(id);
  }
  const rest = [...totals.keys()]
    .filter((id) => !order.includes(id))
    .sort((a, b) => (totals.get(b) ?? 0) - (totals.get(a) ?? 0) || a.localeCompare(b));
  order.push(...rest);

  const series: PersonalChartSeries[] = order.map((id, i) => ({
    key: id,
    name: names.get(id) ?? id,
    color: personalModelColor(i),
  }));
  const legend: PersonalChartLegendItem[] = series.map((s) => ({
    id: s.key,
    label: s.name,
    color: s.color,
  }));
  const data = buckets.map((b, i) => {
    const row: Record<string, string | number> = { label: labels[i] };
    for (const id of order) row[id] = 0;
    for (const m of b.models) {
      row[m.model_id] = metricValue(m, metric);
    }
    return row;
  });
  let max = 0;
  for (const row of data) {
    for (const id of order) {
      const v = row[id];
      if (typeof v === "number" && v > max) max = v;
    }
  }
  return { data, series, legend, max, withDate };
}

/** Whether the range spans more than one local (Asia/Shanghai) day. */
export function personalRangeSpansDays(from: string, to: string): boolean {
  const start = new Date(from);
  const end = new Date(to);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) return false;
  const dayFmt = new Intl.DateTimeFormat("en-CA", {
    timeZone: DISPLAY_TIME_ZONE,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
  return dayFmt.format(start) !== dayFmt.format(end);
}

/** Row display fields for the 「按模型细分」 table (formatted values + bar width). */
export type PersonalModelRowDisplay = {
  modelId: string;
  modelName: string;
  color: string;
  requestsText: string;
  tokensText: string;
  cacheHitText: string;
  ptText: string;
  shareText: string;
  sharePercent: number;
};

export function buildPersonalModelRows(
  rows: readonly PersonalUsageModelRow[],
): PersonalModelRowDisplay[] {
  return rows.map((row, i) => ({
    modelId: row.model_id,
    modelName: row.model_name || row.model_id,
    color: personalModelColor(i),
    requestsText: formatIntCount(row.requests),
    tokensText: formatIntCount(row.total_tokens),
    cacheHitText: formatCacheHitRate(row.cache_hit_rate),
    ptText: formatPersonalPt(row.pt_micro),
    shareText: formatShare(row.share),
    sharePercent: Math.min(100, Math.max(0, (Number.isFinite(row.share) ? row.share : 0) * 100)),
  }));
}
