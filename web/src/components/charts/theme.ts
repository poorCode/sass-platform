/**
 * Shared Recharts styling for the chart primitives: grid stroke `#ccc` (drawn
 * lighter than opaque), tick text `#666`, chart ramp from globals.css
 * (`--chart-2` `#005fce`, `--chart-3` accent blue, `--chart-4` `#42acff`),
 * and the hover cursor colours.
 */
export const CHART_GRID_STROKE = "#ccc";
/** The grid lines paint at roughly 40% strength over white. */
export const CHART_GRID_STROKE_OPACITY = 0.4;
export const CHART_TICK_FILL = "#666";
/** Axis tick labels measure 10px. */
export const CHART_TICK_FONT_SIZE = 10;

/** Bar chart hover cursor band fill (light grey column). */
export const CHART_BAR_CURSOR_FILL = "#f3f3f4";
/** Line chart hover cursor stroke (dashed vertical line). */
export const CHART_LINE_CURSOR_STROKE = "#94949c";

/** Recharts axis tick props: 10px, `#666`. */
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