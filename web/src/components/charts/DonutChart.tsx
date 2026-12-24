"use client";

import type { ReactNode } from "react";
import {
  Cell,
  Pie,
  PieChart,
  ResponsiveContainer,
  Tooltip,
  type TooltipContentProps,
} from "recharts";
import { ChartTooltipContent } from "@/components/charts/ChartTooltip";

export type DonutDatum = {
  /** Slice name shown in the tooltip heading, e.g. "Mobile". */
  name: string;
  /** Numeric value used for slice proportions. */
  value: number;
  /** Display value shown in the tooltip, e.g. "52.3k". */
  display: string;
  /** Slice colour (CSS colour or `var(--chart-*)`). */
  color: string;
};

export type DonutChartProps = {
  /** Slices in draw order (the first slice starts at `startAngle`). */
  data: readonly DonutDatum[];
  /** Inner radius of the ring in px. */
  innerRadius: number;
  /** Outer radius of the ring in px. */
  outerRadius: number;
  /** Angle (deg) where the first slice starts; 0 = 3 o'clock, increasing counter-clockwise. */
  startAngle?: number;
  /** Angle (deg) where the last slice ends. */
  endAngle?: number;
  /** Corner radius of the slice ends in px (rounded caps). */
  cornerRadius?: number;
  /** Chart height in px. */
  height: number;
  /** Centre overlay content (e.g. the big total and its caption). */
  centerLabel?: ReactNode;
  /** Accessible label for the chart wrapper. */
  ariaLabel?: string;
};

/**
 * Donut Chart Primitive (Recharts `PieChart` + `Pie`): slices with rounded
 * ends, optional centre label overlay, and a Recharts hover tooltip that names
 * the hovered slice and shows its display value.
 */
export function DonutChart({
  data,
  innerRadius,
  outerRadius,
  startAngle = 0,
  endAngle = 360,
  cornerRadius = 0,
  height,
  centerLabel,
  ariaLabel,
}: DonutChartProps) {
  const tooltipContent = ({ active, payload }: TooltipContentProps) => {
    if (!active || !payload || payload.length === 0) return null;
    const datum = payload[0]?.payload as DonutDatum | undefined;
    if (!datum) return null;
    return (
      <ChartTooltipContent
        label={datum.name}
        rows={[{ name: "", value: datum.display, color: datum.color }]}
      />
    );
  };

  return (
    <div
      data-slot="donut-chart"
      role="img"
      aria-label={ariaLabel}
      className="relative w-full"
      style={{ height }}
    >
      <ResponsiveContainer width="100%" height="100%">
        <PieChart>
          <Tooltip content={tooltipContent} wrapperStyle={{ outline: "none" }} />
          <Pie
            data={data as DonutDatum[]}
            dataKey="value"
            nameKey="name"
            cx="50%"
            cy="50%"
            innerRadius={innerRadius}
            outerRadius={outerRadius}
            startAngle={startAngle}
            endAngle={endAngle}
            cornerRadius={cornerRadius}
            stroke="none"
            isAnimationActive={false}
          >
            {data.map((datum) => (
              <Cell key={datum.name} fill={datum.color} />
            ))}
          </Pie>
        </PieChart>
      </ResponsiveContainer>
      {centerLabel ? (
        <div
          data-slot="donut-center"
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center"
        >
          {centerLabel}
        </div>
      ) : null}
    </div>
  );
}