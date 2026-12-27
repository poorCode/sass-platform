"use client";

import {
  Bar,
  BarChart as RechartsBarChart,
  CartesianGrid,
  ResponsiveContainer,
  Tooltip,
  XAxis,
  YAxis,
  type TooltipContentProps,
} from "recharts";
import {
  buildSingleSeriesTooltip,
  type ChartTooltipFooter,
} from "@/components/charts/ChartTooltip";
import {
  CHART_BAR_CURSOR_FILL,
  CHART_GRID_STROKE,
  CHART_GRID_STROKE_OPACITY,
  CHART_HEIGHT,
  CHART_MARGIN,
  CHART_TICK_PROPS,
  CHART_X_TICK_MARGIN,
  CHART_Y_AXIS_WIDTH,
  CHART_Y_TICK_MARGIN,
} from "@/components/charts/theme";

export type VerticalBarChartProps = {
  /**
   * Row shape: one string category field (`categoryKey`) plus one numeric
   * value field (`valueKey`).
   */
  data: readonly Record<string, string | number>[];
  /** Field name of the x-axis category labels. */
  categoryKey: string;
  /** Field name of the numeric bar value. */
  valueKey: string;
  /** Series label shown in the hover tooltip, e.g. "sales". */
  name: string;
  /** Bar fill colour (CSS colour or `var(--chart-*)`). */
  color: string;
  /** Fixed y-axis tick values (e.g. [0, 20, 40, 60]); also sets the axis domain. */
  yTicks: readonly number[];
  /** Bar fill radius applied to the top corners (px). */
  radius?: number;
  /** Bar width (px). */
  barSize?: number;
  /** Explicit chart height in px (default 184). */
  height?: number;
  /** Accessible label for the chart wrapper. */
  ariaLabel?: string;
  /** Optional formatter for y-axis tick labels (defaults to plain numbers). */
  yTickFormatter?: (value: number) => string;
  /** Optional formatter for hovered/focused values (e.g. pt or tokens). */
  valueFormatter?: (value: number | string) => string;
  /** Optional tooltip footer row (e.g. the range total `区间合计`). */
  tooltipFooter?: ChartTooltipFooter;
};

/**
 * Vertical Bar Chart Primitive (Recharts wrapper): rounded-top bars in one
 * series, horizontal grid lines `#ccc`, tick text `#666` with no axis or tick
 * lines, and a Recharts hover tooltip with its default grey column band.
 *
 * Recharts entrance animations stay at their defaults. See `HorizontalBarChart`
 * for the horizontal layout built from the same theme exports.
 */
export function VerticalBarChart({
  data,
  categoryKey,
  valueKey,
  name,
  color,
  yTicks,
  radius = 8,
  barSize = 16,
  height = CHART_HEIGHT,
  ariaLabel,
  yTickFormatter,
  valueFormatter,
  tooltipFooter,
}: VerticalBarChartProps) {
  const domainMin = yTicks.length ? yTicks[0] : 0;
  const domainMax = yTicks.length ? yTicks[yTicks.length - 1] : "auto";
  const formatTick = (value: number) =>
    yTickFormatter ? yTickFormatter(value) : String(value);

  const tooltipContent = (props: TooltipContentProps) =>
    buildSingleSeriesTooltip(props, {
      categoryKey,
      valueKey,
      name,
      color,
      valueFormatter,
      footer: tooltipFooter,
    });

  return (
    <div
      data-slot="vertical-bar-chart"
      role="img"
      aria-label={ariaLabel}
      className="w-full"
      style={{ height }}
    >
      <ResponsiveContainer width="100%" height="100%">
        <RechartsBarChart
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
            interval={0}
          />
          <YAxis
            axisLine={false}
            tickLine={false}
            tick={CHART_TICK_PROPS}
            tickMargin={CHART_Y_TICK_MARGIN}
            width={CHART_Y_AXIS_WIDTH}
            domain={[domainMin, domainMax]}
            ticks={yTicks as number[]}
            tickFormatter={formatTick}
            interval={0}
          />
          <Tooltip
            cursor={{ fill: CHART_BAR_CURSOR_FILL }}
            content={tooltipContent}
            wrapperStyle={{ outline: "none" }}
          />
          <Bar
            dataKey={valueKey}
            fill={color}
            radius={radius}
            barSize={barSize}
          />
        </RechartsBarChart>
      </ResponsiveContainer>
    </div>
  );
}