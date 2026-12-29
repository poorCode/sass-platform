import { describe, expect, it } from "vitest";
import {
  PERSONAL_MAX_RANGE_DAYS,
  PERSONAL_MODEL_COLORS,
  PERSONAL_USAGE_RANGES,
  buildPersonalChart,
  buildPersonalMonthKpis,
  buildPersonalModelRows,
  buildPersonalPageHref,
  personalQuotaRequestPageHref,
  buildPersonalUsageApiPath,
  buildPersonalUsageApiQuery,
  defaultPersonalGranularity,
  fillPersonalBuckets,
  formatCacheHitRate,
  formatPersonalPt,
  formatShare,
  personalBucketAxisLabel,
  personalChartTitle,
  personalModelColor,
  personalRangeBounds,
  personalRangeSpansDays,
  validatePersonalCustomRange,
} from "./personalUsageModel";
import { resolvePersonalRange } from "./rangeParams";
import type { PersonalQuotaResp, PersonalUsageBucket } from "./consoleTypes";

// 2026-12-27 18:17:26 Asia/Shanghai (10:17:26Z): local day start is
// 2026-12-26T16:00:00Z.
const NOW = new Date("2026-12-27T10:17:26.000Z");

function bucket(
  start: string,
  over: Partial<PersonalUsageBucket> = {},
): PersonalUsageBucket {
  return {
    bucket_start: start,
    requests: 0,
    total_tokens: 0,
    pt_micro: 0,
    models: [],
    ...over,
  };
}

describe("personal usage ranges (T-PQ-10)", () => {
  it("declares the five range presets", () => {
    expect(PERSONAL_USAGE_RANGES.map((r) => [r.value, r.label])).toEqual([
      ["today", "今天"],
      ["7d", "近 7 天"],
      ["14d", "近 14 天"],
      ["30d", "近 30 天"],
      ["custom", "自定义"],
    ]);
    expect(PERSONAL_MAX_RANGE_DAYS).toBe(30);
  });

  it("computes preset bounds in UTC RFC 3339: today starts at local midnight (Asia/Shanghai)", () => {
    // today: [2026-12-27 00:00 CST, now] = [2026-12-26T16:00:00Z, now].
    expect(personalRangeBounds("today", NOW)).toEqual({
      from: "2026-12-26T16:00:00Z",
      to: "2026-12-27T10:17:26Z",
    });
    // 7d / 14d / 30d are rolling windows ending at now.
    expect(personalRangeBounds("7d", NOW)).toEqual({
      from: "2026-12-20T10:17:26Z",
      to: "2026-12-27T10:17:26Z",
    });
    expect(personalRangeBounds("14d", NOW)).toEqual({
      from: "2026-12-13T10:17:26Z",
      to: "2026-12-27T10:17:26Z",
    });
    expect(personalRangeBounds("30d", NOW)).toEqual({
      from: "2026-11-27T10:17:26Z",
      to: "2026-12-27T10:17:26Z",
    });
  });

  it("starts today at local midnight regardless of the UTC date", () => {
    // 2026-12-27T17:30:00Z is already 2026-12-28 01:30 in Asia/Shanghai.
    const late = new Date("2026-12-27T17:30:00.000Z");
    expect(personalRangeBounds("today", late)).toEqual({
      from: "2026-12-27T16:00:00Z",
      to: "2026-12-27T17:30:00Z",
    });
  });

  it("resolves the URL range: default today (with bounds), known presets pass through", () => {
    const today = personalRangeBounds("today", NOW);
    expect(resolvePersonalRange("", "", "", "", NOW)).toEqual({ range: "today", ...today, granularity: "hour" });
    expect(resolvePersonalRange(undefined, undefined, undefined, undefined, NOW)).toEqual({
      range: "today",
      ...today,
      granularity: "hour",
    });
    expect(resolvePersonalRange("bogus", "", "", "", NOW)).toEqual({ range: "today", ...today, granularity: "hour" });
    for (const value of ["today", "7d", "14d", "30d"] as const) {
      expect(resolvePersonalRange(value, "", "", "", NOW)).toEqual({
        range: value,
        ...personalRangeBounds(value, NOW),
        granularity: value === "today" ? "hour" : "day",
      });
    }
    expect(resolvePersonalRange("7d", "2026-12-01T00:00:00Z", "2026-12-02T00:00:00Z", "", NOW)).toEqual({
      range: "7d",
      ...personalRangeBounds("7d", NOW),
      granularity: "day",
    });
  });

  it("resolves custom ranges only when valid and within the last 30 days", () => {
    const from = "2026-12-01T00:00:00Z";
    const to = "2026-12-10T00:00:00Z";
    const today = personalRangeBounds("today", NOW);
    expect(resolvePersonalRange("custom", from, to, "", NOW)).toEqual({
      range: "custom",
      from,
      to,
      granularity: "day",
    });
    // Invalid / missing / too old / too long / reversed → fall back to today.
    expect(resolvePersonalRange("custom", "", to, "", NOW)).toEqual({ range: "today", ...today, granularity: "hour" });
    expect(resolvePersonalRange("custom", "not-a-date", to, "", NOW)).toEqual({
      range: "today",
      ...today,
      granularity: "hour",
    });
    expect(resolvePersonalRange("custom", from, "2026-12-10T00:00:00+08:00", "", NOW)).toEqual({
      range: "today",
      ...today,
      granularity: "hour",
    });
    expect(resolvePersonalRange("custom", to, from, "", NOW)).toEqual({ range: "today", ...today, granularity: "hour" });
    expect(resolvePersonalRange("custom", "2026-11-01T00:00:00Z", to, "", NOW)).toEqual({
      range: "today",
      ...today,
      granularity: "hour",
    });
    expect(
      resolvePersonalRange("custom", "2026-11-01T00:00:00Z", "2026-12-05T00:00:00Z", "", NOW),
    ).toEqual({ range: "today", ...today, granularity: "hour" });
  });

  it("validates custom bounds with Chinese messages", () => {
    expect(validatePersonalCustomRange("2026-12-01T00:00:00Z", "2026-12-10T00:00:00Z", NOW)).toBeNull();
    expect(validatePersonalCustomRange("", "2026-12-10T00:00:00Z", NOW)).toBe(
      "请输入有效的自定义时间范围",
    );
    expect(validatePersonalCustomRange("nope", "2026-12-10T00:00:00Z", NOW)).toBe(
      "请输入有效的自定义时间范围",
    );
    expect(validatePersonalCustomRange("2026-12-10T00:00:00Z", "2026-12-01T00:00:00Z", NOW)).toBe(
      "开始时间必须早于结束时间",
    );
    // Older than 30 days ago.
    expect(validatePersonalCustomRange("2026-11-01T00:00:00Z", "2026-11-10T00:00:00Z", NOW)).toBe(
      "最多可查过去 30 天",
    );
    // Exactly 30 days ago is allowed, and so is a start within the 1-minute
    // grace (custom seeded from the 近 30 天 preset); older than that is rejected.
    expect(validatePersonalCustomRange("2026-11-27T10:17:26Z", "2026-12-27T10:17:26Z", NOW)).toBeNull();
    expect(validatePersonalCustomRange("2026-11-27T10:16:50Z", "2026-12-27T10:16:50Z", NOW)).toBeNull();
    expect(validatePersonalCustomRange("2026-11-27T10:15:26Z", "2026-12-27T10:15:26Z", NOW)).toBe(
      "最多可查过去 30 天",
    );
    // Longer than 30 days is rejected even when inside the last 30 days.
    expect(validatePersonalCustomRange("2026-11-27T10:16:00Z", "2026-12-27T10:17:26Z", NOW)).toBe(
      "最多可查过去 30 天",
    );
  });

  it("derives granularity: today → hour, multi-day → day, explicit override wins", () => {
    expect(defaultPersonalGranularity("today")).toBe("hour");
    expect(defaultPersonalGranularity("7d")).toBe("day");
    expect(defaultPersonalGranularity("30d")).toBe("day");
    expect(defaultPersonalGranularity("custom")).toBe("day");
    expect(resolvePersonalRange("", "", "", "", NOW).granularity).toBe("hour");
    expect(resolvePersonalRange("7d", "", "", "", NOW).granularity).toBe("day");
    expect(resolvePersonalRange("7d", "", "", "hour", NOW).granularity).toBe("hour");
    expect(resolvePersonalRange("today", "", "", "day", NOW).granularity).toBe("day");
    expect(resolvePersonalRange("today", "", "", "bogus", NOW).granularity).toBe("hour");
    expect(resolvePersonalRange("7d", "", "", "bogus", NOW).granularity).toBe("day");
  });
});

describe("personal usage query builders (T-PQ-10)", () => {
  it("builds the API query string and path", () => {
    const query = buildPersonalUsageApiQuery({
      granularity: "hour",
      from: "2026-12-26T16:00:00Z",
      to: "2026-12-27T10:17:26Z",
    });
    expect(query).toBe(
      "granularity=hour&from=2026-12-26T16%3A00%3A00Z&to=2026-12-27T10%3A17%3A26Z",
    );
    expect(buildPersonalUsageApiPath({
      granularity: "hour",
      from: "2026-12-26T16:00:00Z",
      to: "2026-12-27T10:17:26Z",
    })).toBe(`/personal/usage?${query}`);
  });

  it("adds the model filter and encodes it", () => {
    expect(
      buildPersonalUsageApiQuery({
        granularity: "day",
        from: "2026-12-26T16:00:00Z",
        to: "2026-12-27T10:17:26Z",
        model: "mdl_x",
      }),
    ).toContain("model=mdl_x");
    expect(
      buildPersonalUsageApiPath({
        granularity: "day",
        from: "2026-12-26T16:00:00Z",
        to: "2026-12-27T10:17:26Z",
        model: "mdl x/y",
      }),
    ).toContain("model=mdl+x%2Fy");
  });

  it("builds clean page hrefs omitting defaults", () => {
    expect(buildPersonalPageHref({ range: "today" })).toBe("/personal");
    expect(buildPersonalPageHref({ range: "7d" })).toBe("/personal?range=7d");
    expect(buildPersonalPageHref({ range: "14d", granularity: "day" })).toBe("/personal?range=14d");
    expect(buildPersonalPageHref({ range: "today", granularity: "hour" })).toBe("/personal");
    expect(buildPersonalPageHref({ range: "7d", granularity: "hour" })).toBe(
      "/personal?range=7d&granularity=hour",
    );
    expect(buildPersonalPageHref({ range: "today", granularity: "day" })).toBe(
      "/personal?granularity=day",
    );
    expect(
      buildPersonalPageHref({
        range: "custom",
        from: "2026-12-01T00:00:00Z",
        to: "2026-12-10T00:00:00Z",
      }),
    ).toBe(
      "/personal?range=custom&from=2026-12-01T00%3A00%3A00Z&to=2026-12-10T00%3A00%3A00Z",
    );
    expect(buildPersonalPageHref({ range: "7d", model: "mdl_x" })).toBe(
      "/personal?range=7d&model=mdl_x",
    );
    expect(
      buildPersonalPageHref({
        range: "custom",
        from: "2026-12-01T00:00:00Z",
        to: "2026-12-10T00:00:00Z",
        model: "mdl_x",
      }),
    ).toBe(
      "/personal?range=custom&from=2026-12-01T00%3A00%3A00Z&to=2026-12-10T00%3A00%3A00Z&model=mdl_x",
    );
  });

  it("builds quota-request history pagination hrefs preserving the range/model query", () => {
    expect(personalQuotaRequestPageHref({ range: "today" }, "rc_1")).toBe(
      "/personal?rcursor=rc_1",
    );
    expect(
      personalQuotaRequestPageHref(
        { range: "7d", granularity: "day", model: "mdl_x" },
        "rc 2/x",
      ),
    ).toBe("/personal?range=7d&model=mdl_x&rcursor=rc+2%2Fx");
    expect(
      personalQuotaRequestPageHref(
        {
          range: "custom",
          from: "2026-12-01T00:00:00Z",
          to: "2026-12-10T00:00:00Z",
          granularity: "hour",
        },
        "rc_custom",
      ),
    ).toBe(
      "/personal?range=custom&from=2026-12-01T00%3A00%3A00Z&to=2026-12-10T00%3A00%3A00Z&granularity=hour&rcursor=rc_custom",
    );
    // Empty/null cursor drops rcursor (back to the first page) but keeps filters.
    expect(
      personalQuotaRequestPageHref({ range: "7d", granularity: "hour", model: "mdl_x" }, ""),
    ).toBe("/personal?range=7d&granularity=hour&model=mdl_x");
    expect(personalQuotaRequestPageHref({ range: "today" }, null)).toBe("/personal");
  });
});

describe("personal usage formatting (T-PQ-10)", () => {
  it("formats pt micro-units with the pt unit", () => {
    expect(formatPersonalPt(0)).toBe("0.00 pt");
    expect(formatPersonalPt(200_010_000)).toBe("200.01 pt");
    expect(formatPersonalPt(7_750_500)).toBe("7.7505 pt");
    expect(formatPersonalPt(123_456_789_000)).toBe("123,456.789 pt");
    expect(formatPersonalPt(null)).toBe("—");
    expect(formatPersonalPt(Number.NaN)).toBe("—");
  });

  it("formats the cache hit rate (null → —)", () => {
    expect(formatCacheHitRate(0.955)).toBe("95.5%");
    expect(formatCacheHitRate(1)).toBe("100.0%");
    expect(formatCacheHitRate(0)).toBe("0.0%");
    expect(formatCacheHitRate(null)).toBe("—");
    expect(formatCacheHitRate(undefined)).toBe("—");
  });

  it("formats a share (0..1) as a percent", () => {
    expect(formatShare(0)).toBe("0.0%");
    expect(formatShare(0.5806)).toBe("58.1%");
    expect(formatShare(1)).toBe("100.0%");
    expect(formatShare(Number.NaN)).toBe("—");
  });

  it("maps model index to a stable chart color", () => {
    expect(personalModelColor(0)).toBe(personalModelColor(PERSONAL_MODEL_COLORS.length));
    expect(personalModelColor(0)).not.toBe(personalModelColor(1));
  });

  it("builds the month KPI row from the quota period", () => {
    const quota: Pick<PersonalQuotaResp, "period_start" | "month"> = {
      period_start: "2026-12-01T00:00:00Z",
      month: { requests: 1234, total_tokens: 2300, pt_micro: 42_500_000, covered_models: 2 },
    };
    expect(buildPersonalMonthKpis(quota)).toEqual({
      requestsText: "1,234",
      tokensText: "2,300",
      ptText: "42.50 pt",
      coveredModelsText: "2 个",
      sinceText: "自 2026-12-01 起累计",
    });
  });
});


describe("personal bucket axis labels and gap filling", () => {
  it("labels hours and days in Asia/Shanghai", () => {
    expect(personalBucketAxisLabel("2026-12-26T16:00:00Z", "hour")).toBe("00:00");
    expect(personalBucketAxisLabel("2026-12-27T02:00:00Z", "hour")).toBe("10:00");
    expect(personalBucketAxisLabel("2026-12-27T02:00:00Z", "hour", true)).toBe("12-27 10:00");
    expect(personalBucketAxisLabel("2026-12-27T00:00:00Z", "day")).toBe("12-27");
    expect(personalBucketAxisLabel("2026-12-27T00:00:00Z", "day", true)).toBe("12-27");
    expect(personalBucketAxisLabel("bad", "hour")).toBe("bad");
  });

  it("fills missing hour buckets with zeros across the half-open range", () => {
    const existing = [
      bucket("2026-12-26T16:00:00Z", { requests: 2, total_tokens: 10, pt_micro: 1_000_000 }),
      bucket("2026-12-26T19:00:00Z", { requests: 1, total_tokens: 5, pt_micro: 500_000 }),
    ];
    const filled = fillPersonalBuckets(
      existing,
      "2026-12-26T16:00:00Z",
      "2026-12-26T20:00:00Z",
      "hour",
    );
    expect(filled.map((b) => b.bucket_start)).toEqual([
      "2026-12-26T16:00:00Z",
      "2026-12-26T17:00:00Z",
      "2026-12-26T18:00:00Z",
      "2026-12-26T19:00:00Z",
    ]);
    expect(filled[0].requests).toBe(2);
    expect(filled[1]).toEqual({
      bucket_start: "2026-12-26T17:00:00Z",
      requests: 0,
      total_tokens: 0,
      pt_micro: 0,
      models: [],
    });
    expect(filled[2].pt_micro).toBe(0);
    expect(filled[3].pt_micro).toBe(500_000);
  });

  it("fills day buckets from the first aligned day inside the range", () => {
    const filled = fillPersonalBuckets(
      [bucket("2026-12-26T00:00:00Z", { pt_micro: 42 })],
      "2026-12-24T12:00:00Z",
      "2026-12-27T10:17:26Z",
      "day",
    );
    expect(filled.map((b) => b.bucket_start)).toEqual([
      "2026-12-25T00:00:00Z",
      "2026-12-26T00:00:00Z",
      "2026-12-27T00:00:00Z",
    ]);
    expect(filled[1].pt_micro).toBe(42);
    expect(filled[0].pt_micro).toBe(0);
  });

  it("returns the existing buckets when the range contains no aligned bucket", () => {
    const existing = [bucket("2026-12-26T16:00:00Z", { pt_micro: 5 })];
    expect(fillPersonalBuckets(existing, "2026-12-26T16:10:00Z", "2026-12-26T16:50:00Z", "hour")).toEqual(
      existing,
    );
  });
});

describe("personal chart series builder", () => {
  const buckets = [
    bucket("2026-12-26T16:00:00Z", {
      pt_micro: 3_000_000,
      total_tokens: 300,
      models: [
        { model_id: "mdl_x", model_name: "gpt-x", requests: 2, total_tokens: 200, pt_micro: 2_000_000 },
        { model_id: "mdl_y", model_name: "claude-x", requests: 1, total_tokens: 100, pt_micro: 1_000_000 },
      ],
    }),
    bucket("2026-12-26T17:00:00Z", {
      pt_micro: 1_500_000,
      total_tokens: 150,
      models: [
        { model_id: "mdl_x", model_name: "gpt-x", requests: 1, total_tokens: 150, pt_micro: 1_500_000 },
      ],
    }),
  ];

  it("builds a single total series (pt or tokens)", () => {
    const pt = buildPersonalChart({
      buckets,
      metric: "pt",
      mode: "total",
      granularity: "hour",
      withDate: false,
    });
    expect(pt.data).toEqual([
      { label: "00:00", total: 3_000_000 },
      { label: "01:00", total: 1_500_000 },
    ]);
    expect(pt.series).toEqual([{ key: "total", name: "花费", color: personalModelColor(0) }]);
    expect(pt.max).toBe(3_000_000);
    expect(pt.legend).toEqual([{ id: "total", label: "花费", color: personalModelColor(0) }]);

    const tokens = buildPersonalChart({
      buckets,
      metric: "tokens",
      mode: "total",
      granularity: "hour",
      withDate: false,
    });
    expect(tokens.data).toEqual([
      { label: "00:00", total: 300 },
      { label: "01:00", total: 150 },
    ]);
    expect(tokens.series[0].name).toBe("Tokens");
  });

  it("builds one series per model with zero-filled gaps", () => {
    const chart = buildPersonalChart({
      buckets,
      metric: "pt",
      mode: "model",
      granularity: "hour",
      withDate: false,
      modelOrder: ["mdl_x", "mdl_y"],
    });
    expect(chart.series).toEqual([
      { key: "mdl_x", name: "gpt-x", color: personalModelColor(0) },
      { key: "mdl_y", name: "claude-x", color: personalModelColor(1) },
    ]);
    expect(chart.data).toEqual([
      { label: "00:00", mdl_x: 2_000_000, mdl_y: 1_000_000 },
      { label: "01:00", mdl_x: 1_500_000, mdl_y: 0 },
    ]);
    expect(chart.max).toBe(2_000_000);
    expect(chart.legend.map((l) => l.label)).toEqual(["gpt-x", "claude-x"]);
  });

  it("falls back to descending model pt order when no modelOrder is given", () => {
    const chart = buildPersonalChart({
      buckets,
      metric: "tokens",
      mode: "model",
      granularity: "hour",
      withDate: false,
    });
    expect(chart.series.map((s) => s.key)).toEqual(["mdl_x", "mdl_y"]);
    expect(chart.data[0]).toEqual({ label: "00:00", mdl_x: 200, mdl_y: 100 });
  });

  it("returns an empty chart for no buckets", () => {
    const chart = buildPersonalChart({
      buckets: [],
      metric: "pt",
      mode: "model",
      granularity: "day",
      withDate: true,
    });
    expect(chart.data).toEqual([]);
    expect(chart.series).toEqual([]);
    expect(chart.max).toBe(0);
  });

  it("detects multi-day ranges for hour label dates", () => {
    expect(personalRangeSpansDays("2026-12-26T16:00:00Z", "2026-12-27T10:17:26Z")).toBe(false);
    expect(personalRangeSpansDays("2026-12-20T10:17:26Z", "2026-12-27T10:17:26Z")).toBe(true);
    expect(personalRangeSpansDays("bad", "2026-12-27T10:17:26Z")).toBe(false);
  });

  it("builds model breakdown row display fields", () => {
    const rows = buildPersonalModelRows([
      {
        model_id: "mdl_x",
        model_name: "gpt-x",
        requests: 5,
        input_tokens: 400,
        cache_read_tokens: 150,
        total_tokens: 700,
        cache_hit_rate: 150 / 550,
        pt_micro: 4_500_000,
        share: 4.5 / 7.7505,
      },
      {
        model_id: "mdl_y",
        model_name: "claude-x",
        requests: 1,
        input_tokens: 0,
        cache_read_tokens: 0,
        total_tokens: 80,
        cache_hit_rate: null,
        pt_micro: 0,
        share: 0,
      },
    ]);
    expect(rows[0]).toEqual({
      modelId: "mdl_x",
      modelName: "gpt-x",
      color: personalModelColor(0),
      requestsText: "5",
      tokensText: "700",
      cacheHitText: "27.3%",
      ptText: "4.50 pt",
      shareText: "58.1%",
      sharePercent: 4.5 / 7.7505 * 100,
    });
    expect(rows[1].cacheHitText).toBe("—");
    expect(rows[1].shareText).toBe("0.0%");
    expect(rows[1].ptText).toBe("0.00 pt");
  });

  it("titles the chart cards by range and granularity", () => {
    expect(personalChartTitle("pt", "today", "hour")).toBe("今日花费（按小时）");
    expect(personalChartTitle("tokens", "today", "hour")).toBe("今日 Tokens（按小时）");
    expect(personalChartTitle("pt", "7d", "day")).toBe("花费（按天）");
    expect(personalChartTitle("tokens", "custom", "hour")).toBe("Tokens（按小时）");
  });
});
