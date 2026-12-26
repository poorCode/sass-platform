"use client";

import { Button } from "@heroui/react";

/**
 * Trailing "清除筛选" action of a list filter row (docs/architecture/
 * console-ia.md §7「列表交互约定」): rendered only when at least one filter
 * is active.
 */
export function ClearFiltersButton({ onClear }: { onClear: () => void }) {
  return (
    <Button size="sm" variant="ghost" onPress={onClear}>
      清除筛选
    </Button>
  );
}
