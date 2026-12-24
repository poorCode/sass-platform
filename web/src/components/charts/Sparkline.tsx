"use client";

import { useId } from "react";
import {
  Area,
  ComposedChart,
  Line,
  ResponsiveContainer,
  YAxis,
} from "recharts";

export type SparklineProps = {
  /**
   * Series values sampled left to right. Values are plotted against the fixed
   * `domain` (default [0, 120]) so every card's sparkline shares the same
   * vertical headroom.
   */
  data: readonly number[];
  /** Stroke and area colour (CSS colour or `var(--color-*)`). */
  color: string;
  /** Chart height in px (default 64, bleeding to the bottom of a KPI card). */
  height?: number;
  /** Explicit y-axis domain; defaults to [0, 120]. */
  domain?: readonly [number, number];
  /** Accessible label for the chart wrapper. */
  ariaLabel?: string;
};

/**
 * Sparkline Primitive: a tiny Recharts area+line chart with no axes, ticks or
 * gridlines, for KPI cards. A 2px solid line sits over a vertical colour fade,
 * and the area fades out toward the left/right edges of the card.
 */
export function Sparkline({
  data,
  color,
  height = 64,
  domain = [0, 120],
  ariaLabel,
}: SparklineProps) {
  const gradientId = `sparkline-fill-${useId().replace(/[^a-zA-Z0-9_-]/g, "")}`;
  const rows = data.map((value, index) => ({ index, value }));

  return (
    <div
      data-slot="sparkline"
      role="img"
      aria-label={ariaLabel}
      className="w-full"
      style={{
        height,
        maskImage:
          "linear-gradient(to right, transparent, black 40px, black calc(100% - 40px), transparent)",
        WebkitMaskImage:
          "linear-gradient(to right, transparent, black 40px, black calc(100% - 40px), transparent)",
      }}
    >
      <ResponsiveContainer width="100%" height="100%">
        <ComposedChart
          data={rows}
          margin={{ top: 0, right: 4, bottom: 0, left: 4 }}
        >
          <defs>
            <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor={color} stopOpacity={0.16} />
              <stop offset="100%" stopColor={color} stopOpacity={0.02} />
            </linearGradient>
          </defs>
          <YAxis hide domain={[domain[0], domain[1]]} />
          <Area
            type="monotone"
            dataKey="value"
            stroke="none"
            fill={`url(#${gradientId})`}
            isAnimationActive={false}
            dot={false}
            activeDot={false}
          />
          <Line
            type="monotone"
            dataKey="value"
            stroke={color}
            strokeWidth={2}
            dot={false}
            activeDot={false}
            isAnimationActive={false}
          />
        </ComposedChart>
      </ResponsiveContainer>
    </div>
  );
}