/**
 * Pure helpers for the `/models` 模型价格 page (console-ia §5.9): URL query
 * parsing/builders, price display rows and badges. No React or Next imports
 * so Vitest covers it directly (T-PQ-10 Web).
 */
import { CONSOLE_LIST_LIMIT } from "./consoleModel";
import { formatMoney, formatPt } from "./format";
import { buildQueryString } from "./query";
import type { ModelItem, ModelSummaryResp } from "./consoleTypes";

export type ModelsSort = "name" | "price";
export type ModelsBudget = "" | "non_budget" | "budget";

/** KPI values shown at the top of the /models page (from GET /models/summary). */
export type ModelsKpis = {
  availableValue: string;
  nonBudgetValue: string;
  maxPriceValue: string;
  maxPriceModel: string;
  minPriceValue: string;
  minPriceModel: string;
};

/**
 * Formats the GET /models/summary response into the four KPI card values.
 * max/min show `—` when no callable model has a current price version.
 */
export function buildModelsKpis(
  summary: ModelSummaryResp | null | undefined,
): ModelsKpis {
  const available = summary?.available_count ?? 0;
  const nonBudget = summary?.non_budget_count ?? 0;
  const max = summary?.max_input_price ?? null;
  const min = summary?.min_input_price ?? null;
  return {
    availableValue: `${available} 个`,
    nonBudgetValue: `${nonBudget} 个`,
    maxPriceValue: max ? formatUsdPerM(max.input_price) : "—",
    maxPriceModel: max ? max.model_name : "暂无生效价格",
    minPriceValue: min ? formatUsdPerM(min.input_price) : "—",
    minPriceModel: min ? min.model_name : "暂无生效价格",
  };
}

/** Resolves the `?sort=` value; unknown/empty falls back to "name". */
export function parseModelsSort(raw: string | null | undefined): ModelsSort {
  return raw === "price" ? "price" : "name";
}

/** Resolves the `?budget=` value; "all"/unknown/empty → "" (no filter). */
export function parseModelsBudget(raw: string | null | undefined): ModelsBudget {
  if (raw === "non_budget" || raw === "budget") return raw;
  return "";
}

export type ModelsQueryInput = {
  q?: string;
  sort?: ModelsSort | string;
  budget?: ModelsBudget | string;
  cursor?: string;
  limit?: number;
};

/** GET /console/api/models query string (default sort=name omitted). */
export function buildModelsApiQuery(input: ModelsQueryInput): string {
  const sort = parseModelsSort(input.sort);
  const budget = parseModelsBudget(input.budget);
  return buildQueryString({
    limit: input.limit ?? CONSOLE_LIST_LIMIT,
    q: input.q?.trim() ?? "",
    sort: sort === "price" ? "price" : "",
    budget: budget || "",
    cursor: input.cursor ?? "",
  });
}

/** Page href (`/models?...`) omitting defaults and empty values. */
export function modelsHref(input: ModelsQueryInput): string {
  const sort = parseModelsSort(input.sort);
  const budget = parseModelsBudget(input.budget);
  const query = buildQueryString({
    q: input.q?.trim() ?? "",
    sort: sort === "price" ? "price" : "",
    budget: budget || "",
    cursor: input.cursor ?? "",
  });
  return query ? `/models?${query}` : "/models";
}

/** USD list price per 1M tokens, e.g. `$1.00 /M`. */
export function formatUsdPerM(microUsd: number | null | undefined): string {
  if (microUsd === null || microUsd === undefined) return "—";
  return `${formatMoney(microUsd)} /M`;
}

/** Discounted pt unit price per 1M tokens, e.g. `1.50 /M pt`. */
export function formatPtPerM(microPt: number | null | undefined): string {
  if (microPt === null || microPt === undefined) return "—";
  return `${formatPt(microPt)} /M pt`;
}

/**
 * Whether the model has a current price version. The API always returns a
 * `price` object, with `effective_from` empty when no version is active.
 */
export function hasCurrentPrice(model: ModelItem): boolean {
  return Boolean(model.price && model.price.effective_from);
}

export type PriceBadge = { label: string; tone: "default" | "accent" | "success" };

/** Card badge: 不扣预算 (multiplier 0), 原价 (1.0) or 折后价 (other non-zero). */
export function priceBadge(model: Pick<ModelItem, "pt_multiplier_micro">): PriceBadge {
  if (model.pt_multiplier_micro === 0) return { label: "不扣预算", tone: "accent" };
  if (model.pt_multiplier_micro === 1_000_000) return { label: "原价", tone: "default" };
  return { label: "折后价", tone: "success" };
}

export type ModelPriceRow = {
  key: "input" | "output" | "cache_read" | "cache_write";
  label: string;
  usd: number | null;
  pt: number | null;
};

/** Price rows shown on a model card: 输入 / 输出 / 缓存读, plus 缓存写 only when set. */
export function modelPriceRows(model: ModelItem): ModelPriceRow[] {
  if (!hasCurrentPrice(model)) return [];
  const rows: ModelPriceRow[] = [
    { key: "input", label: "输入", usd: model.price.input_price, pt: model.pt_input_price },
    { key: "output", label: "输出", usd: model.price.output_price, pt: model.pt_output_price },
    {
      key: "cache_read",
      label: "缓存读",
      usd: model.price.cache_read_price,
      pt: model.pt_cache_read_price,
    },
  ];
  if (model.price.cache_write_price !== null && model.price.cache_write_price !== undefined) {
    rows.push({
      key: "cache_write",
      label: "缓存写",
      usd: model.price.cache_write_price,
      pt: model.pt_cache_write_price,
    });
  }
  return rows;
}
