import type { ReactElement, ReactNode } from "react";
import type { TooltipContentProps } from "recharts";

export type ChartTooltipRow = {
  /** Series name shown beside the dot, e.g. "sales", "Organic". */
  name: string;
  /** Raw value converted to text, e.g. "44", "18000". */
  value: number | string;
  /** Dot colour (CSS colour or `var(--chart-*)`). */
  color: string;
};

/** Optional summary row at the bottom of a tooltip (e.g. 区间合计). */
export type ChartTooltipFooter = {
  /** Footer label, e.g. "区间合计". */
  label: string;
  /** Formatted footer value, e.g. "6.00 pt". */
  value: string;
};

export type ChartTooltipContentProps = {
  /** Heading line, e.g. the category "05" or month "Aug". */
  label?: ReactNode;
  rows: ChartTooltipRow[];
  /**
   * Optional footer row rendered below the series rows, e.g. the range total
   * on the /personal usage charts (`区间合计：6.00 pt`).
   */
  footer?: ChartTooltipFooter;
};

/**
 * Tooltip body shared by the chart wrappers: a white rounded card with the
 * category label on top and one row per series — coloured dot, series name on
 * the left, bold value right-aligned. An optional footer row shows a summary
 * (e.g. the range total) below a separator.
 */
export function ChartTooltipContent({ label, rows, footer }: ChartTooltipContentProps) {
  return (
    <div
      role="tooltip"
      className="min-w-[120px] rounded-xl border border-separator bg-overlay px-3 py-2 text-xs shadow-lg"
    >
      {label != null ? (
        <div className="mb-1 font-medium leading-4 text-muted">{label}</div>
      ) : null}
      <ul className="flex flex-col gap-1">
        {rows.map((row) => (
          <li
            key={row.name}
            className="flex items-center justify-between gap-4 leading-4 text-muted"
          >
            <span className="flex items-center gap-1.5">
              <span
                aria-hidden="true"
                className="size-2 shrink-0 rounded-full"
                style={{ backgroundColor: row.color }}
              />
              {row.name ? <span>{row.name}</span> : null}
            </span>
            <span className="font-semibold tabular-nums text-foreground">
              {row.value}
            </span>
          </li>
        ))}
      </ul>
      {footer ? (
        <div
          data-testid="chart-tooltip-footer"
          className="mt-1.5 flex items-center justify-between gap-4 border-t border-separator pt-1.5 leading-4 text-muted"
        >
          <span>{`${footer.label}：`}</span>
          <span className="font-semibold tabular-nums text-foreground">{footer.value}</span>
        </div>
      ) : null}
    </div>
  );
}

type TooltipPayloadProps = Pick<TooltipContentProps, "active" | "label" | "payload">;

export type ChartTooltipSeries = {
  /** Field name of the numeric series in each data row. */
  key: string;
  /** Series name shown beside the dot, e.g. "Organic". */
  name: string;
  /** Dot colour (CSS colour or `var(--chart-*)`). */
  color: string;
  /** Optional value formatter for the hovered numeric value (e.g. pt/tokens). */
  valueFormatter?: (value: number | string) => string;
};

/**
 * Builds the ChartTooltipContent element for a single-series chart from
 * Recharts' active/label/payload props. Returns null when inactive. When
 * `preferLabel` is true the Recharts label wins over the data row's category
 * field; otherwise the row's category field is used.
 */
export function buildSingleSeriesTooltip(
  { active, label, payload }: TooltipPayloadProps,
  {
    categoryKey,
    valueKey,
    name,
    color,
    preferLabel = true,
    valueFormatter,
    footer,
  }: {
    categoryKey: string;
    valueKey: string;
    name: string;
    color: string;
    preferLabel?: boolean;
    valueFormatter?: (value: number | string) => string;
    footer?: ChartTooltipFooter;
  },
): ReactElement | null {
  if (!active || !payload || payload.length === 0) return null;
  const row = (payload[0]?.payload ?? {}) as Record<string, string | number>;
  const category = preferLabel
    ? String(label ?? row[categoryKey] ?? "")
    : String(row[categoryKey] ?? "");
  const rawValue = (payload[0]?.value as number | string | undefined) ?? row[valueKey] ?? "";
  const rows: ChartTooltipRow[] = [
    {
      name,
      value: valueFormatter ? valueFormatter(rawValue) : rawValue,
      color,
    },
  ];
  return <ChartTooltipContent label={category} rows={rows} footer={footer} />;
}

/**
 * Builds the ChartTooltipContent element for a multi-series chart (one row per
 * series at the hovered category). Returns null when inactive.
 */
export function buildSeriesTooltip(
  { active, label, payload }: TooltipPayloadProps,
  series: readonly ChartTooltipSeries[],
  valueFormatter?: (value: number | string) => string,
  footer?: ChartTooltipFooter,
): ReactElement | null {
  if (!active || !payload || payload.length === 0) return null;
  const category = String(label ?? "");
  const rows: ChartTooltipRow[] = series.map((s) => {
    const hit = payload.find((p) => p.dataKey === s.key);
    const rawValue = (hit?.value as number | string | undefined) ?? "";
    const format = s.valueFormatter ?? valueFormatter;
    return {
      name: s.name,
      value: format ? format(rawValue) : rawValue,
      color: s.color,
    };
  });
  return <ChartTooltipContent label={category} rows={rows} footer={footer} />;
}
