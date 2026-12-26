"use client";

import { OpsFilterRow } from "@/components/ops";
import { MODEL_STATUSES, modelStatusLabel } from "@/lib/opsModel";

const STATUS_OPTIONS = MODEL_STATUSES.map((value) => ({
  value,
  label: modelStatusLabel(value),
}));

/** Filter row for `/ops/models` (console-ia §7「列表交互约定」). */
export function ModelsFilterForm({ status, q }: { status: string; q: string }) {
  return (
    <OpsFilterRow
      path="/ops/models"
      ariaLabel="筛选模型"
      label="搜索 model_name"
      placeholder="输入模型名称关键词"
      status={status}
      q={q}
      statusOptions={STATUS_OPTIONS}
    />
  );
}
