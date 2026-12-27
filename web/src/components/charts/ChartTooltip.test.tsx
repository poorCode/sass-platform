import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import {
  ChartTooltipContent,
  buildSeriesTooltip,
  buildSingleSeriesTooltip,
} from "./ChartTooltip";

describe("ChartTooltipContent footer", () => {
  it("renders rows without a footer by default", () => {
    const html = renderToStaticMarkup(
      <ChartTooltipContent
        label="10:00"
        rows={[{ name: "花费", value: "1.00 pt", color: "#005fce" }]}
      />,
    );
    expect(html).toContain("role=\"tooltip\"");
    expect(html).toContain("花费");
    expect(html).toContain("1.00 pt");
    expect(html).not.toContain("chart-tooltip-footer");
    expect(html).not.toContain("区间合计");
  });

  it("renders the optional footer row (区间合计) below the series rows", () => {
    const html = renderToStaticMarkup(
      <ChartTooltipContent
        label="10:00"
        rows={[{ name: "花费", value: "1.00 pt", color: "#005fce" }]}
        footer={{ label: "区间合计", value: "6.00 pt" }}
      />,
    );
    expect(html).toContain("data-testid=\"chart-tooltip-footer\"");
    expect(html).toContain("区间合计：");
    expect(html).toContain("6.00 pt");
    // Footer comes after the series list.
    expect(html.indexOf("chart-tooltip-footer")).toBeGreaterThan(html.indexOf("1.00 pt"));
  });

  it("passes the footer through the single-series and multi-series tooltip builders", () => {
    const footer = { label: "区间合计", value: "3,700 tokens" };
    const single = buildSingleSeriesTooltip(
      {
        active: true,
        label: "10:00",
        payload: [{ value: 1200, payload: { label: "10:00" }, graphicalItemId: "bar" } as never],
      },
      { categoryKey: "label", valueKey: "total", name: "Tokens", color: "#005fce", footer },
    );
    expect(renderToStaticMarkup(single!)).toContain("3,700 tokens");

    const multi = buildSeriesTooltip(
      {
        active: true,
        label: "10:00",
        payload: [{ dataKey: "mdl_x", value: 1000, graphicalItemId: "line" } as never],
      },
      [{ key: "mdl_x", name: "gpt-x", color: "#005fce" }],
      undefined,
      footer,
    );
    const html = renderToStaticMarkup(multi!);
    expect(html).toContain("gpt-x");
    expect(html).toContain("区间合计：");
    expect(html).toContain("3,700 tokens");

    // Inactive builders still return null even with a footer.
    expect(
      buildSingleSeriesTooltip(
        { active: false, label: "10:00", payload: [] },
        { categoryKey: "label", valueKey: "total", name: "Tokens", color: "#005fce", footer },
      ),
    ).toBeNull();
    expect(
      buildSeriesTooltip(
        { active: false, label: "10:00", payload: [] },
        [{ key: "mdl_x", name: "gpt-x", color: "#005fce" }],
        undefined,
        footer,
      ),
    ).toBeNull();
  });
});
