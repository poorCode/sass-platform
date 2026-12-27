"use client";

import {
  CartesianGrid,
  Line,
  LineChart as RechartsLineChart,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
  type TooltipContentProps,
} from "recharts";
import {
  buildSeriesTooltip,
  type ChartTooltipFooter,
  type ChartTooltipSeries,
} from "@/components/charts/ChartTooltip";
import {
  CHART_GRID_STROKE,
  CHART_GRID_STROKE_OPACITY,
  CHART_HEIGHT,
  CHART_LINE_CURSOR_STROKE,
  CHART_MARGIN,
  CHART_TICK_PROPS,
  CHART_X_TICK_MARGIN,
  CHART_Y_AXIS_WIDTH,
  CHART_Y_TICK_MARGIN,
} from "@/components/charts/theme";

export type LineSeries = ChartTooltipSeries;

export type MultiLineChartProps = {
  /** Rows with one string category field (`categoryKey`) and numeric series fields. */
  data: readonly Record<string, string | number>[];
  /** Field name of the x-axis category labels. */
  categoryKey: string;
  /** One or more line series drawn on the shared x-axis. */
  series: readonly LineSeries[];
  /** Fixed y-axis tick values (e.g. [0, 5000, 10000, 20000]). */
  yTicks: readonly number[];
  /**
   * Explicit y-axis domain [min, max] (e.g. [0, 22000]); defaults to
   * [first tick, last tick].
   */
  yDomain?: readonly [number, number];
  /** Formats y-axis tick labels; defaults to plain numbers. */
  yTickFormatter?: (value: number) => string;
  /** Curve interpolation; `monotone` for smooth curves (default `linear`). */
  type?: "linear" | "monotone";
  /** Draw static dots on the line (default false). */
  dot?: boolean;
  /**
   * Explicit x-axis tick labels to show (e.g. every other day). When omitted
   * every category label is drawn.
   */
  xTicks?: readonly string[];
  /** Y-axis width in px (default `CHART_Y_AXIS_WIDTH`, 25). */
  yAxisWidth?: number;
  /** Chart height in px (default 184). */
  height?: number;
  /** Accessible label for the chart wrapper. */
  ariaLabel?: string;
  /** Optional formatter for hovered values (e.g. pt or tokens). */
  valueFormatter?: (value: number | string) => string;
  /** Optional tooltip footer row (e.g. the range total `区间合计`). */
  tooltipFooter?: ChartTooltipFooter;
};

/**
 * Multi-series Line Chart Primitive (Recharts wrapper): one or more solid
 * lines (no static dots by default), horizontal grid lines `#ccc`, tick text
 * `#666`, a dashed vertical hover cursor and the Recharts hover tooltip
 * listing every series value for the hovered category.
 *
 * Recharts entrance animations and the default active dot stay enabled. Use
 * `type="monotone"` for smooth curves and `dot` to draw static points.
 */
export function MultiLineChart({
  data,
  categoryKey,
  series,
  yTicks,
  yDomain,
  yTickFormatter,
  type = "linear",
  dot = false,
  xTicks,
  yAxisWidth = CHART_Y_AXIS_WIDTH,
  height = CHART_HEIGHT,
  ariaLabel,
  valueFormatter,
  tooltipFooter,
}: MultiLineChartProps) {
  const formatTick = (value: number) =>
    yTickFormatter ? yTickFormatter(value) : String(value);

  const tooltipContent = (props: TooltipContentProps) =>
    buildSeriesTooltip(props, series, valueFormatter, tooltipFooter);

  return (
    <div
      data-slot="multi-line-chart"
      role="img"
      aria-label={ariaLabel}
      className="w-full"
      style={{ height }}
    >
      <ResponsiveContainer width="100%" height="100%">
        <RechartsLineChart
          data={data as Record<string, string | number>[]}
          margin={CHART_MARGIN}
        >
          <CartesianGrid
            vertical={false}
            stroke={CHART_GRID_STROKE}
            strokeOpacity={CHART_GRID_STROKE_OPACITY}
            strokeDasharray="0"
          />
          <XAxis
            dataKey={categoryKey}
            axisLine={false}
            tickLine={false}
            tick={CHART_TICK_PROPS}
            tickMargin={CHART_X_TICK_MARGIN}
            interval={xTicks ? "preserveEnd" : 0}
            ticks={xTicks ? ([...xTicks] as string[]) : undefined}
            padding={{ left: 0, right: 0 }}
          />
          <YAxis
            axisLine={false}
            tickLine={false}
            tick={CHART_TICK_PROPS}
            tickMargin={CHART_Y_TICK_MARGIN}
            width={yAxisWidth}
            domain={
              yDomain ? [yDomain[0], yDomain[1]] : [yTicks[0], yTicks[yTicks.length - 1]]
            }
            ticks={yTicks as number[]}
            tickFormatter={formatTick}
            interval={0}
          />
          <Tooltip
            cursor={{
              stroke: CHART_LINE_CURSOR_STROKE,
              strokeWidth: 1,
              strokeDasharray: "4 4",
            }}
            content={tooltipContent}
            wrapperStyle={{ outline: "none" }}
          />
          {series.map((s) => (
            <Line
              key={s.key}
              type={type}
              dataKey={s.key}
              name={s.name}
              stroke={s.color}
              strokeWidth={2}
              dot={dot ? { r: 2.5, strokeWidth: 0, fill: s.color } : false}
            />
          ))}
        </RechartsLineChart>
      </ResponsiveContainer>
    </div>
  );
}