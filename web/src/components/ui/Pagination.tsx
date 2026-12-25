"use client";

import { Pagination as HeroPagination } from "@heroui/react";
import { ChevronLeftIcon, ChevronRightIcon } from "@/components/icons";

export type PaginationProps = {
  /** Total number of pages (>= 1). */
  totalPages: number;
  /** Current 1-based page number. */
  page: number;
  onPageChange: (page: number) => void;
  /** Accessible label for the nav landmark. */
  ariaLabel?: string;
  className?: string;
};

/** Compact page list: first, last and a window around the current page. */
export function pageWindow(page: number, totalPages: number, radius = 1): (number | "ellipsis")[] {
  if (totalPages <= 0) return [];
  const pages = new Set<number>([1, totalPages, page]);
  for (let i = page - radius; i <= page + radius; i++) {
    if (i >= 1 && i <= totalPages) pages.add(i);
  }
  const sorted = [...pages].sort((a, b) => a - b);
  const out: (number | "ellipsis")[] = [];
  for (let i = 0; i < sorted.length; i++) {
    if (i > 0 && sorted[i] - sorted[i - 1] > 1) out.push("ellipsis");
    out.push(sorted[i]);
  }
  return out;
}

/**
 * Console Pagination primitive wrapping HeroUI v3 `Pagination` with Chinese
 * previous/next labels and an ellipsis window (docs/architecture/console-ia.md §6).
 */
export function Pagination({
  totalPages,
  page,
  onPageChange,
  ariaLabel = "分页",
  className,
}: PaginationProps) {
  if (totalPages <= 1) return null;
  const items = pageWindow(page, totalPages);
  return (
    <HeroPagination aria-label={ariaLabel} className={className}>
      <HeroPagination.Content>
        <HeroPagination.Item>
          <HeroPagination.Previous
            isDisabled={page <= 1}
            onPress={() => onPageChange(Math.max(1, page - 1))}
          >
            <ChevronLeftIcon className="size-4" />
            <span>上一页</span>
          </HeroPagination.Previous>
        </HeroPagination.Item>
        {items.map((item, index) =>
          item === "ellipsis" ? (
            <HeroPagination.Item key={`ellipsis-${index}`}>
              <HeroPagination.Ellipsis />
            </HeroPagination.Item>
          ) : (
            <HeroPagination.Item key={item}>
              <HeroPagination.Link
                isActive={item === page}
                aria-label={`第 ${item} 页`}
                onPress={() => onPageChange(item)}
              >
                {item}
              </HeroPagination.Link>
            </HeroPagination.Item>
          ),
        )}
        <HeroPagination.Item>
          <HeroPagination.Next
            isDisabled={page >= totalPages}
            onPress={() => onPageChange(Math.min(totalPages, page + 1))}
          >
            <span>下一页</span>
            <ChevronRightIcon className="size-4" />
          </HeroPagination.Next>
        </HeroPagination.Item>
      </HeroPagination.Content>
    </HeroPagination>
  );
}
