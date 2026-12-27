import { describe, expect, it } from "vitest";
import {
  buildModelsApiQuery,
  buildModelsKpis,
  formatPtPerM,
  formatUsdPerM,
  hasCurrentPrice,
  modelPriceRows,
  modelsHref,
  parseModelsBudget,
  parseModelsSort,
  priceBadge,
} from "./modelsModel";
import type { ModelItem } from "./consoleTypes";

function model(overrides: Partial<ModelItem> = {}): ModelItem {
  return {
    id: "gpt-x",
    model_name: "gpt-x",
    provider: "openai",
    modalities: ["text"],
    context_window: 128000,
    max_output_tokens: 4096,
    status: "active",
    deprecated_at: null,
    price: {
      input_price: 1_000_000,
      output_price: 2_000_000,
      cache_read_price: 250_000,
      cache_write_price: null,
      effective_from: "2026-01-01T00:00:00Z",
      effective_to: null,
    },
    pt_multiplier_micro: 1_000_000,
    pt_input_price: 1_000_000,
    pt_output_price: 2_000_000,
    pt_cache_read_price: 250_000,
    pt_cache_write_price: null,
    billing_unit: "per_1m_tokens",
    created: 1_730_000_000,
    ...overrides,
  };
}

describe("models page query parsing", () => {
  it("accepts only known sort and budget values", () => {
    expect(parseModelsSort("price")).toBe("price");
    expect(parseModelsSort("name")).toBe("name");
    expect(parseModelsSort("")).toBe("name");
    expect(parseModelsSort("bogus")).toBe("name");

    expect(parseModelsBudget("non_budget")).toBe("non_budget");
    expect(parseModelsBudget("budget")).toBe("budget");
    expect(parseModelsBudget("")).toBe("");
    expect(parseModelsBudget("all")).toBe("");
    expect(parseModelsBudget("bogus")).toBe("");
  });
});

describe("models page query builders", () => {
  it("builds the API query with limit, q, sort=price only when non-default, budget, cursor", () => {
    expect(buildModelsApiQuery({})).toBe("limit=20");
    expect(
      buildModelsApiQuery({ q: "  claude ", sort: "name", budget: "", cursor: "abc" }),
    ).toBe("limit=20&q=claude&cursor=abc");
    expect(
      buildModelsApiQuery({ q: "gpt", sort: "price", budget: "non_budget", cursor: "" }),
    ).toBe("limit=20&q=gpt&sort=price&budget=non_budget");
    expect(buildModelsApiQuery({ limit: 5 })).toBe("limit=5");
  });

  it("builds the page href omitting defaults and empty values", () => {
    expect(modelsHref({})).toBe("/models");
    expect(modelsHref({ q: " ", sort: "name", budget: "", cursor: "" })).toBe("/models");
    expect(modelsHref({ q: "claude" })).toBe("/models?q=claude");
    expect(modelsHref({ sort: "price" })).toBe("/models?sort=price");
    expect(modelsHref({ budget: "non_budget", cursor: "cur1" })).toBe(
      "/models?budget=non_budget&cursor=cur1",
    );
    expect(modelsHref({ q: "a", sort: "price", budget: "budget" })).toBe(
      "/models?q=a&sort=price&budget=budget",
    );
  });
});

describe("price formatting helpers", () => {
  it("formats USD and pt per-1M-token prices", () => {
    expect(formatUsdPerM(1_000_000)).toBe("$1.00 /M");
    expect(formatUsdPerM(250_000)).toBe("$0.25 /M");
    expect(formatUsdPerM(null)).toBe("—");
    expect(formatUsdPerM(undefined)).toBe("—");

    expect(formatPtPerM(0)).toBe("0.00 /M pt");
    expect(formatPtPerM(1_000_000)).toBe("1.00 /M pt");
    expect(formatPtPerM(1_500_000)).toBe("1.50 /M pt");
    expect(formatPtPerM(375_000)).toBe("0.375 /M pt");
    expect(formatPtPerM(null)).toBe("—");
  });
});

describe("model price badge and rows", () => {
  it("marks non-budget, list-price and discounted models", () => {
    expect(priceBadge(model({ pt_multiplier_micro: 0 }))).toEqual({
      label: "不扣预算",
      tone: "accent",
    });
    expect(priceBadge(model({ pt_multiplier_micro: 1_000_000 }))).toEqual({
      label: "原价",
      tone: "default",
    });
    expect(priceBadge(model({ pt_multiplier_micro: 1_500_000 }))).toEqual({
      label: "折后价",
      tone: "success",
    });
  });

  it("returns input/output/cache-read rows and includes cache-write only when non-null", () => {
    const plain = modelPriceRows(model());
    expect(plain.map((r) => r.key)).toEqual(["input", "output", "cache_read"]);
    expect(plain[0]).toEqual({ key: "input", label: "输入", usd: 1_000_000, pt: 1_000_000 });
    expect(plain[2]).toEqual({
      key: "cache_read",
      label: "缓存读",
      usd: 250_000,
      pt: 250_000,
    });

    const withWrite = modelPriceRows(
      model({
        price: {
          input_price: 1_000_000,
          output_price: 2_000_000,
          cache_read_price: 250_000,
          cache_write_price: 1_250_000,
          effective_from: "2026-01-01T00:00:00Z",
          effective_to: null,
        },
        pt_cache_write_price: 1_875_000,
      }),
    );
    expect(withWrite.map((r) => r.key)).toEqual([
      "input",
      "output",
      "cache_read",
      "cache_write",
    ]);
    expect(withWrite[3]).toEqual({
      key: "cache_write",
      label: "缓存写",
      usd: 1_250_000,
      pt: 1_875_000,
    });
  });

  it("treats a model without a current price version as having no price rows", () => {
    const noPrice = model({
      price: {
        input_price: 0,
        output_price: 0,
        cache_read_price: null,
        cache_write_price: null,
        effective_from: "",
        effective_to: null,
      },
      pt_input_price: null,
      pt_output_price: null,
      pt_cache_read_price: null,
      pt_cache_write_price: null,
    });
    expect(hasCurrentPrice(noPrice)).toBe(false);
    expect(modelPriceRows(noPrice)).toEqual([]);
    expect(hasCurrentPrice(model())).toBe(true);
  });
});

describe("buildModelsKpis", () => {
  it("formats summary counts and price extremes for the four KPI cards", () => {
    expect(
      buildModelsKpis({
        available_count: 3,
        non_budget_count: 1,
        max_input_price: { model_name: "claude-x", input_price: 3_000_000 },
        min_input_price: { model_name: "embed-x", input_price: 100_000 },
      }),
    ).toEqual({
      availableValue: "3 个",
      nonBudgetValue: "1 个",
      maxPriceValue: "$3.00 /M",
      maxPriceModel: "claude-x",
      minPriceValue: "$0.10 /M",
      minPriceModel: "embed-x",
    });
  });

  it("handles a missing summary or missing extremes", () => {
    expect(buildModelsKpis(null)).toEqual({
      availableValue: "0 个",
      nonBudgetValue: "0 个",
      maxPriceValue: "—",
      maxPriceModel: "暂无生效价格",
      minPriceValue: "—",
      minPriceModel: "暂无生效价格",
    });
    expect(
      buildModelsKpis({
        available_count: 2,
        non_budget_count: 2,
        max_input_price: null,
        min_input_price: null,
      }),
    ).toMatchObject({ availableValue: "2 个", nonBudgetValue: "2 个", maxPriceValue: "—" });
  });
});
