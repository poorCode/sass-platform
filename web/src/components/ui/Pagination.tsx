"use client";

import { useRouter } from "next/navigation";
import { Pagination as HeroPagination, cn } from "@heroui/react";
import { ChevronLeftIcon, ChevronRightIcon } from "@/components/icons";

export type PaginationProps = {
  /** Total number of pages known so far (>= 1). */
  totalPages: number;
  /** Current 1-based page number. */
  page: number;
  /** Client-side page change handler. */
  onPageChange?: (page: number) => void;
  /**
   * Server Component pages: href of each page (index = page − 1), navigated
   * with `router.push` (functions cannot cross the Server → Client boundary).
   */
  pageHrefs?: readonly string[];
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
 * Pagination primitive wrapping HeroUI v3 `Pagination` (numbered page links,
 * 上一页 / 下一页, ellipsis window) for the cursor-paginated lists
 * (docs/architecture/console-ia.md §7, CODING_STANDARDS.md). Renders nothing
 * for a single-page list.
 */
export function Pagination({
  totalPages,
  page,
  onPageChange,
  pageHrefs,
  ariaLabel = "分页",
  className,
}: PaginationProps) {
  const router = useRouter();
  if (totalPages <= 1) return null;
  const items = pageWindow(page, totalPages);
  const go = (target: number) => {
    const next = Math.min(Math.max(1, target), totalPages);
    if (onPageChange) {
      onPageChange(next);
      return;
    }
    const href = pageHrefs?.[next - 1];
    if (href) router.push(href);
  };
  return (
    <HeroPagination aria-label={ariaLabel} className={cn("justify-center", className)}>
      <HeroPagination.Content>
        <HeroPagination.Item>
          <HeroPagination.Previous
            isDisabled={page <= 1}
            onPress={() => go(page - 1)}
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
                onPress={() => go(item)}
              >
                {item}
              </HeroPagination.Link>
            </HeroPagination.Item>
          ),
        )}
        <HeroPagination.Item>
          <HeroPagination.Next
            isDisabled={page >= totalPages}
            onPress={() => go(page + 1)}
          >
            <span>下一页</span>
            <ChevronRightIcon className="size-4" />
          </HeroPagination.Next>
        </HeroPagination.Item>
      </HeroPagination.Content>
    </HeroPagination>
  );
}
