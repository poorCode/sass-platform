"use client";

import { useRouter } from "next/navigation";
import { ClearFiltersButton, FilterCapsule, SearchCapsule, type FilterCapsuleOption } from "@/components/ui";
import { buildQueryString } from "@/lib/query";

export type OpsFilterRowProps = {
  /** Route the filter row lives on, e.g. "/ops/models". */
  path: string;
  /** Accessible name of the search region. */
  ariaLabel: string;
  /** Search capsule label + placeholder. */
  label: string;
  placeholder: string;
  /** Status filter name (default "状态"). */
  statusName?: string;
  /** Current `?status=` value ("" = all). */
  status: string;
  /** Current `?q=` value. */
  q: string;
  statusOptions: readonly FilterCapsuleOption[];
};

/**
 * Shared filter row of the ops list pages (`/ops/models`, `/ops/orgs`;
 * docs/architecture/console-ia.md §7「列表交互约定」): a debounced search
 * capsule + status filter capsule + "清除筛选". Every change writes
 * `?status=&q=` into the URL (dropping any cursor) so the Server Component
 * re-fetches; the query input replaces, capsule choices push.
 */
export function OpsFilterRow({
  path,
  ariaLabel,
  label,
  placeholder,
  statusName = "状态",
  status,
  q,
  statusOptions,
}: OpsFilterRowProps) {
  const router = useRouter();

  const apply = (nextStatus: string, nextQuery: string, replace = false) => {
    const query = buildQueryString({ status: nextStatus, q: nextQuery.trim() });
    const href = query ? `${path}?${query}` : path;
    if (replace) {
      router.replace(href);
      return;
    }
    router.push(href);
  };

  const hasFilters = Boolean(status || q);

  return (
    <div role="search" aria-label={ariaLabel} className="flex flex-wrap items-center gap-2">
      <SearchCapsule
        label={label}
        placeholder={placeholder}
        value={q}
        onCommit={(next) => apply(status, next, true)}
      />
      <FilterCapsule
        name={statusName}
        ariaLabel="状态筛选"
        value={status}
        allLabel="全部状态"
        options={statusOptions}
        onChange={(next) => apply(next, q)}
      />
      {hasFilters ? <ClearFiltersButton onClear={() => router.push(path)} /> : null}
    </div>
  );
}
