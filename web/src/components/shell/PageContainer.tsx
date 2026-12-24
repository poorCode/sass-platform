import type { ReactNode } from "react";
import { cn } from "@heroui/react";
import {
  BLOCK_GAP_CLASS,
  PAGE_CONTAINER_PADDING_CLASS,
  PAGE_CONTAINER_WIDTH_CLASS,
  type PageContainerWidth,
} from "@/lib/layout";

export type { PageContainerWidth };

type PageContainerProps = {
  width?: PageContainerWidth;
  className?: string;
  children?: ReactNode;
};

/**
 * Page Container used by every route page: centred, with 20px side padding,
 * 16px top, 40px bottom, a 16px vertical gap between blocks, and the route's
 * max width — `wide` (1200px wrapper / 1160px content) or `narrow` (1024px
 * wrapper / 984px content). Cards and grids nested inside use
 * `GRID_GAP_CLASS` (12px) for KPI/chart grids.
 */
export function PageContainer({
  width = "wide",
  className,
  children,
}: PageContainerProps) {
  return (
    <div
      role="region"
      aria-label="Page content"
      className={cn(
        "mx-auto flex w-full flex-col",
        BLOCK_GAP_CLASS,
        PAGE_CONTAINER_PADDING_CLASS,
        PAGE_CONTAINER_WIDTH_CLASS[width],
        className,
      )}
    >
      {children}
    </div>
  );
}