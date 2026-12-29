/**
 * Pure helpers for the `/personal` 用量与花费 section (docs/architecture/
 * console-ia.md §5.9, docs/api/console-api.md §2.11): range resolution (via
 * lib/rangeParams.ts), query builders, display formatting (pt / share / cache
 * hit rate), chart series building with zero-filled buckets, and the month KPI
 * row. No React or Next imports so Vitest covers it directly (T-PQ-10 Web).
 */
import { formatPt } from "./format";
import { buildQueryString } from "./query";
import {
  buildPersonalUsageApiQuery,
  defaultPersonalGranularity,
  toRfc3339,
} from "./rangeParams";
import type { PersonalUsageApiInput } from "./rangeParams";
import type { PersonalGranularity, PersonalUsageRange } from "./rangeParams";
import type {
  PersonalQuotaResp,
  PersonalUsageBucket,
  PersonalUsageModelRow,
} from "./consoleTypes";

export {
  PERSONAL_CUSTOM_START_TOLERANCE_MS,
  PERSONAL_MAX_RANGE_DAYS,
  buildPersonalUsageApiQuery,
  defaultPersonalGranularity,
  localDayStart,
  personalRangeBounds,
  resolvePersonalRange,
  validatePersonalCustomRange,
  type PersonalGranularity,
  type PersonalUsagePreset,
  type PersonalUsageRange,
  type ResolvedPersonalRange,
} from "./rangeParams";

/** Range presets shown in the 用量与花费 header (「今天」 is the default). */
export const PERSONAL_USAGE_RANGES = [
  { value: "today", label: "今天" },
  { value: "7d", label: "近 7 天" },
  { value: "14d", label: "近 14 天" },
  { value: "30d", label: "近 30 天" },
  { value: "custom", label: "自定义" },
] as const;

/** Display timezone shared with format.ts (Asia/Shanghai, UTC+8, no DST). */
const DISPLAY_TIME_ZONE = "Asia/Shanghai";

/**
 * Chart palette for the per-model series (matched to the 「按模型细分」 row
 * dots). `--chart-model-*` tokens from globals.css (light and dark themes
 * each define the ramp) so more than five models still get distinct colors.
 */
export const PERSONAL_MODEL_COLORS = [
  "var(--chart-model-1)",
  "var(--chart-model-2)",
  "var(--chart-model-3)",
  "var(--chart-model-4)",
  "var(--chart-model-5)",
  "var(--chart-model-6)",
  "var(--chart-model-7)",
  "var(--chart-model-8)",
] as const;

/** Stable chart/dot color for a model at position `index`. */
export function personalModelColor(index: number): string {
  const i = ((Math.trunc(index) % PERSONAL_MODEL_COLORS.length) + PERSONAL_MODEL_COLORS.length) %
    PERSONAL_MODEL_COLORS.length;
  return PERSONAL_MODEL_COLORS[i];
}

export type { PersonalUsageApiInput };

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

/**
 * Formats micro-pt with the `pt` unit: `200.01 pt`, `0.00 pt` (— when invalid).
 * Delegates to the shared formatPt formatter so pt display matches the rest
 * of the console.
 */
export function formatPersonalPt(microPt: number | null | undefined): string {
  const text = formatPt(microPt);
  return text === "—" ? text : `${text} pt`;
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
