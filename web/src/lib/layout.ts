/**
 * Page Container layout constants shared by the shell and pages.
 *
 * Measurements at 1440×900 (sidebar expanded): the main column is 1200px wide
 * (240px sidebar + 1200px main = 1440px). The Page Container centres its
 * content with 20px side padding:
 * - `wide`: `max-w-7xl` (1280px) wrapper, clamped to the 1200px main column →
 *   1160px content (x = 260 → 1420). Collapsed sidebar grows it to 1280px
 *   (1240px content).
 * - `narrow`: `max-w-5xl` (1024px) wrapper → 984px content.
 *
 * Padding is 20px side, 16px top, 40px bottom. Blocks stack with a 16px gap;
 * KPI/chart grids use a 12px gap.
 */
export type PageContainerWidth = "wide" | "narrow";

/** Tailwind max-width class for each route wrapper. */
export const PAGE_CONTAINER_WIDTH_CLASS: Record<PageContainerWidth, string> = {
  wide: "max-w-7xl",
  narrow: "max-w-5xl",
};

/** Wrapper padding: 20px side padding, 16px top, 40px bottom. */
export const PAGE_CONTAINER_PADDING_CLASS = "px-5 pt-4 pb-10";

/** 16px vertical gap between content blocks inside a route wrapper. */
export const BLOCK_GAP_CLASS = "gap-4";

/** 12px gap inside KPI and chart grids (`gap-3`). */
export const GRID_GAP_CLASS = "gap-3";