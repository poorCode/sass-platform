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
import { buildSingleSeriesTooltip } from "@/components/charts/ChartTooltip";
import {
  CHART_BAR_CURSOR_FILL,
  CHART_GRID_STROKE,
  CHART_GRID_STROKE_OPACITY,
  CHART_TICK_FILL,
  CHART_TICK_FONT_SIZE,
  CHART_TICK_PROPS,
  CHART_Y_TICK_MARGIN,
} from "@/components/charts/theme";

export type HorizontalBarChartProps = {
  /** Row shape: one string category field (`categoryKey`) plus one numeric value field. */
  data: readonly Record<string, string | number>[];
  /** Field name of the y-axis category labels. */
  categoryKey: string;
  /** Field name of the numeric bar value. */
  valueKey: string;
  /** Series label shown in the hover tooltip, e.g. "Sessions". */
  name: string;
  /** Bar fill colour (CSS colour or `var(--chart-*)`). */
  color: string;
  /** Fixed x-axis tick values (e.g. [0, 7500, 15000, 22500, 30000]). */
  xTicks: readonly number[];
  /** Explicit x-axis domain [min, max]; defaults to [first tick, last tick]. */
  xDomain?: readonly [number, number];
  /** Formats x-axis tick labels; defaults to plain numbers. */
  xTickFormatter?: (value: number) => string;
  /** Splits a long y-axis category label onto multiple lines. */
  wrapCategory?: (label: string) => readonly string[];
  /** Y-axis width in px (fits the channel labels). */
  yAxisWidth?: number;
  /** Bar thickness in px (default 16). */
  barSize?: number;
  /** Explicit chart height in px. */
  height: number;
  /** Accessible label for the chart wrapper. */
  ariaLabel?: string;
};

type AxisTickProps = {
  x?: number | string;
  y?: number | string;
  className?: string;
  payload?: { value?: string | number };
  wrapCategory?: (label: string) => readonly string[];
};

/**
 * Custom y-axis tick that wraps a long category label onto multiple lines via
 * `wrapCategory`. Declared at module scope so React sees a stable component
 * type; Recharts passes `wrapCategory` through when cloning the tick element.
 */
function WrappedCategoryTick({
  x,
  y,
  className,
  payload,
  wrapCategory = (label) => [label],
}: AxisTickProps) {
  const label = String(payload?.value ?? "");
  const lines = wrapCategory(label);
  const anchorX = Number(x ?? 0);
  const centerY = Number(y ?? 0);
  const lineHeight = 11;
  const firstY = centerY - ((lines.length - 1) * lineHeight) / 2;
  return (
    <g transform={`translate(${anchorX},${firstY})`}>
      <text
        x={0}
        y={0}
        className={className}
        textAnchor="end"
        dominantBaseline="central"
        fill={CHART_TICK_FILL}
        fontSize={CHART_TICK_FONT_SIZE}
      >
        {lines.map((line, index) => (
          <tspan key={line} x={0} dy={index === 0 ? 0 : lineHeight}>
            {line}
          </tspan>
        ))}
      </text>
    </g>
  );
}

/**
 * Horizontal Bar Chart Primitive (Recharts `BarChart layout="vertical"`): one
 * series of horizontal bars with rounded right ends, vertical grid lines `#ccc`
 * at 40% opacity, `#666` tick text and a Recharts hover tooltip naming the
 * category, series and value.
 */
export function HorizontalBarChart({
  data,
  categoryKey,
  valueKey,
  name,
  color,
  xTicks,
  xDomain,
  xTickFormatter,
  wrapCategory = (label) => [label],
  yAxisWidth = 104,
  barSize = 16,
  height,
  ariaLabel,
}: HorizontalBarChartProps) {
  const formatTick = (value: number) =>
    xTickFormatter ? xTickFormatter(value) : String(value);

  const tooltipContent = (props: TooltipContentProps) =>
    buildSingleSeriesTooltip(props, {
      categoryKey,
      valueKey,
      name,
      color,
      preferLabel: false,
    });

  return (
    <div
      data-slot="horizontal-bar-chart"
      role="img"
      aria-label={ariaLabel}
      className="w-full"
      style={{ height }}
    >
      <ResponsiveContainer width="100%" height="100%">
        <RechartsBarChart
          data={data as Record<string, string | number>[]}
          layout="vertical"
          margin={{ top: 6, right: 8, bottom: 0, left: 5 }}
          barCategoryGap={24}
        >
          <CartesianGrid
            horizontal={false}
            stroke={CHART_GRID_STROKE}
            strokeOpacity={CHART_GRID_STROKE_OPACITY}
            strokeDasharray="0"
          />
          <XAxis
            type="number"
            axisLine={false}
            tickLine={false}
            tick={CHART_TICK_PROPS}
            tickMargin={3}
            domain={xDomain ? [xDomain[0], xDomain[1]] : [xTicks[0], xTicks[xTicks.length - 1]]}
            ticks={xTicks as number[]}
            tickFormatter={formatTick}
            interval={0}
          />
          <YAxis
            type="category"
            dataKey={categoryKey}
            axisLine={false}
            tickLine={false}
            tick={<WrappedCategoryTick wrapCategory={wrapCategory} />}
            tickMargin={CHART_Y_TICK_MARGIN + 4}
            width={yAxisWidth}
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
            barSize={barSize}
            radius={[0, 8, 8, 0]}
          />
        </RechartsBarChart>
      </ResponsiveContainer>
    </div>
  );
}