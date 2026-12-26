"use client";

import NextLink from "next/link";
import { Button, buttonVariants, cn } from "@heroui/react";

export type CursorPaginationProps = {
  /** True when a cursor is active (the list is not on the first page). */
  hasPrev: boolean;
  /** True when the API returned a next cursor. */
  hasNext: boolean;
  /** Back to the first page (drops the cursor). Client-side navigation. */
  onFirst?: () => void;
  /** Go to the page identified by the next cursor. Client-side navigation. */
  onNext?: () => void;
  /** Server-side alternative to `onFirst`: link to the first page. */
  prevHref?: string;
  /** Server-side alternative to `onNext`: link to the next page. */
  nextHref?: string;
  /** Accessible label of the navigation region (default "分页"). */
  ariaLabel?: string;
  className?: string;
};

/**
 * Cursor pagination bar shared by the console and ops list pages
 * (docs/api/console-api.md §4: opaque `cursor` + `next_cursor`). Renders
 * nothing for a single-page list. Client pages pass `onFirst`/`onNext`;
 * Server Components pass `prevHref`/`nextHref` (Next.js `Link`).
 */
export function CursorPagination({
  hasPrev,
  hasNext,
  onFirst,
  onNext,
  prevHref,
  nextHref,
  ariaLabel = "分页",
  className,
}: CursorPaginationProps) {
  if (!hasPrev && !hasNext) return null;
  return (
    <nav
      data-slot="cursor-pagination"
      aria-label={ariaLabel}
      className={cn("flex items-center justify-between gap-2", className)}
    >
      {hasPrev ? (
        prevHref !== undefined ? (
          <NextLink href={prevHref} className={buttonVariants({ size: "sm", variant: "ghost" })}>
            返回第一页
          </NextLink>
        ) : (
          <Button size="sm" variant="ghost" onPress={onFirst}>
            返回第一页
          </Button>
        )
      ) : (
        <span />
      )}
      {hasNext ? (
        nextHref !== undefined ? (
          <NextLink href={nextHref} className={buttonVariants({ size: "sm", variant: "secondary" })}>
            下一页
          </NextLink>
        ) : (
          <Button size="sm" variant="secondary" onPress={onNext}>
            下一页
          </Button>
        )
      ) : null}
    </nav>
  );
}
