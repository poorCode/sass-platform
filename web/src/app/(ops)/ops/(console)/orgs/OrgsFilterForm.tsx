"use client";

import { useRouter } from "next/navigation";
import { ClearFiltersButton, FilterCapsule, SearchCapsule } from "@/components/ui";
import { orgStatusLabel } from "@/lib/opsModel";
import { buildQueryString } from "@/lib/query";

const ORG_STATUSES = ["active", "suspended"] as const;
const STATUS_OPTIONS = ORG_STATUSES.map((value) => ({ value, label: orgStatusLabel(value) }));

/**
 * Filter row for `/ops/orgs` (console-ia §7「列表交互约定」): a debounced
 * search capsule + status filter capsule + "清除筛选". Every change writes
 * `?status=&q=` into the URL (dropping any cursor) so the Server Component
 * re-fetches; the query input updates with `replace`, capsule choices push.
 */
export function OrgsFilterForm({ status, q }: { status: string; q: string }) {
  const router = useRouter();

  const buildHref = (nextStatus: string, nextQuery: string) => {
    const next = buildQueryString({
      status: nextStatus,
      q: nextQuery.trim(),
    });
    return next ? `/ops/orgs?${next}` : "/ops/orgs";
  };

  const apply = (nextStatus: string, nextQuery: string, replace = false) => {
    const href = buildHref(nextStatus, nextQuery);
    if (replace) {
      router.replace(href);
      return;
    }
    router.push(href);
  };

  const hasFilters = Boolean(status || q);

  return (
    <div
      role="search"
      aria-label="筛选 Organization"
      className="flex flex-wrap items-center gap-2"
    >
      <SearchCapsule
        label="搜索名称或 ID"
        placeholder="搜索 Organization 名称或 ID…"
        value={q}
        onCommit={(next) => apply(status, next, true)}
      />
      <FilterCapsule
        name="状态"
        ariaLabel="状态筛选"
        value={status}
        allLabel="全部状态"
        options={STATUS_OPTIONS}
        onChange={(next) => apply(next, q)}
      />
      {hasFilters ? (
        <ClearFiltersButton onClear={() => router.push("/ops/orgs")} />
      ) : null}
    </div>
  );
}
