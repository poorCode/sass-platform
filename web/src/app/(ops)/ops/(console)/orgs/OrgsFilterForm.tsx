"use client";

import { OpsFilterRow } from "@/components/ops";
import { orgStatusLabel } from "@/lib/opsModel";

const ORG_STATUSES = ["active", "suspended"] as const;
const STATUS_OPTIONS = ORG_STATUSES.map((value) => ({ value, label: orgStatusLabel(value) }));

/** Filter row for `/ops/orgs` (console-ia §7「列表交互约定」). */
export function OrgsFilterForm({ status, q }: { status: string; q: string }) {
  return (
    <OpsFilterRow
      path="/ops/orgs"
      ariaLabel="筛选 Organization"
      label="搜索名称或 ID"
      placeholder="输入 Organization 名称或 ID"
      status={status}
      q={q}
      statusOptions={STATUS_OPTIONS}
    />
  );
}
