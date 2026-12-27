/**
 * Project-owned Chart Primitives wrapping Recharts.
 *
 * Global conventions: horizontal grid lines stroke `#ccc`, axis tick text
 * `#666`, no axis or tick lines, default Recharts hover tooltips rendered
 * through `ChartTooltipContent`, colours from the `--chart-*` ramp in
 * globals.css.
 *
 * Available charts:
 * - `VerticalBarChart` — single-series vertical bars with rounded tops.
 * - `MultiLineChart` — one or more solid line series (no static dots).
 * - `Sparkline` — tiny axis-less area+line for KPI cards.
 * - `DonutChart` — donut with centre label and sector hover tooltip.
 * - `HorizontalBarChart` — single-series horizontal bars.
 * - `ChartLegend` — non-clickable chart legend list.
 */
export { VerticalBarChart, type VerticalBarChartProps } from "./BarChart";
export {
  MultiLineChart,
  type LineSeries,
  type MultiLineChartProps,
} from "./LineChart";
export { Sparkline, type SparklineProps } from "./Sparkline";
export { DonutChart, type DonutChartProps, type DonutDatum } from "./DonutChart";
export {
  HorizontalBarChart,
  type HorizontalBarChartProps,
} from "./HorizontalBarChart";
export {
  ChartTooltipContent,
  type ChartTooltipContentProps,
  type ChartTooltipFooter,
  type ChartTooltipRow,
} from "./ChartTooltip";
export {
  ChartLegend,
  type ChartLegendItem,
  type ChartLegendProps,
} from "./ChartLegend";
export {
  CHART_BAR_CURSOR_FILL,
  CHART_GRID_STROKE,
  CHART_LINE_CURSOR_STROKE,
  CHART_TICK_FILL,
  CHART_TICK_FONT_SIZE,
  CHART_TICK_PROPS,
} from "./theme";