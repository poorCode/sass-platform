/**
 * Shared Recharts styling for the chart primitives. Colours come from the
 * theme-aware CSS variables in globals.css (`--chart-grid`, `--chart-tick`,
 * `--chart-bar-cursor`, `--chart-line-cursor`, `--chart-*`) so charts follow
 * the light / dark theme.
 */
export const CHART_GRID_STROKE = "var(--chart-grid)";
/** The grid lines paint at roughly 40% strength over the surface. */
export const CHART_GRID_STROKE_OPACITY = 0.4;
export const CHART_TICK_FILL = "var(--chart-tick)";
/** Axis tick labels measure 10px. */
export const CHART_TICK_FONT_SIZE = 10;

/** Bar chart hover cursor band fill. */
export const CHART_BAR_CURSOR_FILL = "var(--chart-bar-cursor)";
/** Line chart hover cursor stroke (dashed vertical line). */
export const CHART_LINE_CURSOR_STROKE = "var(--chart-line-cursor)";

/** Recharts axis tick props: 10px, theme tick colour. */
export const CHART_TICK_PROPS = {
  fill: CHART_TICK_FILL,
  fontSize: CHART_TICK_FONT_SIZE,
} as const;

/**
 * Plot geometry: 5px left margin + a 25px y-axis (ticks right-aligned against
 * the axis), 12px top margin, 8px right inset, and the 30px x-axis below the
 * 142px-tall plot area.
 */
export const CHART_MARGIN = { top: 12, right: 8, bottom: 0, left: 5 } as const;
export const CHART_Y_AXIS_WIDTH = 25;
export const CHART_X_TICK_MARGIN = 8;
export const CHART_Y_TICK_MARGIN = 2;
/** Default chart height (142px plot + 30px x-axis + 12px top). */
export const CHART_HEIGHT = 184;