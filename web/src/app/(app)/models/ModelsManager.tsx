"use client";

import { useRouter } from "next/navigation";
import { Button, Card, Chip, cn } from "@heroui/react";
import {
  ClearFiltersButton,
  EmptyState,
  FilterCapsule,
  Kpi,
  Pagination,
  SearchCapsule,
} from "@/components/ui";
import { StatusChip } from "@/components/console";
import { formatTokens } from "@/lib/format";
import { cursorPaginationState, serializeCursorTrail } from "@/lib/cursorPagination";
import {
  buildModelsKpis,
  formatPtPerM,
  formatUsdPerM,
  hasCurrentPrice,
  modelPriceRows,
  modelsHref,
  parseModelsBudget,
  priceBadge,
  type ModelsBudget,
  type ModelsSort,
} from "@/lib/modelsModel";
import type { ModelItem, ModelSummaryResp } from "@/lib/consoleTypes";

const BUDGET_OPTIONS = [
  { value: "non_budget", label: "不扣预算" },
  { value: "budget", label: "扣预算" },
] as const;

const MODALITY_LABELS: Record<string, string> = {
  text: "文本",
  image: "图像",
  audio: "音频",
  embeddings: "向量",
};

function modalityLabel(value: string): string {
  return MODALITY_LABELS[value] ?? value;
}

/**
 * `/models` client surface (console-ia §5.7a): four KPI cards, search capsule
 * (`?q=`), budget filter capsule (`?budget=`), sort toggle (`?sort=`) and a
 * responsive card grid with cursor pagination (`?cursor=`). Filters/actions
 * write the URL query so the Server Component re-fetches; search uses
 * `router.replace` (debounced), filter/sort/pagination use `router.push`.
 */
export function ModelsManager({
  summary,
  models,
  initialQ,
  sort,
  budget,
  cursorTrail,
  nextCursor,
}: {
  summary: ModelSummaryResp | null;
  models: ModelItem[];
  initialQ: string;
  sort: ModelsSort;
  budget: ModelsBudget;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  cursorTrail: string[];
  nextCursor: string | null;
}) {
  const pager = cursorPaginationState(cursorTrail, nextCursor);
  const router = useRouter();
  const kpis = buildModelsKpis(summary);
  const q = initialQ.trim();
  const hasFilters = q !== "" || budget !== "" || sort !== "name";

  const navigate = (
    updates: { q?: string; sort?: ModelsSort; budget?: ModelsBudget | ""; cursor?: string },
    opts: { replace?: boolean } = {},
  ) => {
    const href = modelsHref({
      q: updates.q ?? initialQ,
      sort: updates.sort ?? sort,
      budget: updates.budget ?? budget,
      cursor: updates.cursor ?? "",
    });
    if (opts.replace) {
      router.replace(href);
    } else {
      router.push(href);
    }
  };

  const clearFilters = () => router.push("/models");

  return (
    <div className="flex flex-col gap-4">
      <div
        data-testid="models-kpi-grid"
        className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4"
      >
        <Kpi title="可用模型" value={kpis.availableValue} />
        <Kpi
          title="不扣预算模型"
          value={kpis.nonBudgetValue}
          description="费用由公司承担，不计入你的预算"
        />
        <Kpi
          title="最高输入价"
          value={kpis.maxPriceValue}
          description={kpis.maxPriceModel}
        />
        <Kpi
          title="最低输入价"
          value={kpis.minPriceValue}
          description={kpis.minPriceModel}
        />
      </div>

      <div className="flex flex-col gap-1">
        <h2 className="text-base font-semibold leading-6 text-foreground">全部模型</h2>
        <p className="text-sm leading-5 text-muted">
          原价 = 列表价（USD / 1M tokens）；折后价 = 预算账本实际扣除（pt / 1M tokens）。
        </p>
      </div>

      <div
        role="search"
        aria-label="搜索模型"
        className="flex flex-wrap items-center gap-2"
      >
        <SearchCapsule
          label="搜索模型名称"
          placeholder="输入模型名称关键词"
          value={initialQ}
          onCommit={(next) => navigate({ q: next, cursor: "" }, { replace: true })}
        />
        <FilterCapsule
          name="预算"
          ariaLabel="预算筛选"
          value={budget}
          allLabel="全部"
          options={BUDGET_OPTIONS}
          onChange={(next) => navigate({ budget: parseModelsBudget(next), cursor: "" })}
        />
        <SortToggle
          sort={sort}
          onChange={(next) => navigate({ sort: next, cursor: "" })}
        />
        {hasFilters ? <ClearFiltersButton onClear={clearFilters} /> : null}
      </div>

      {models.length === 0 ? (
        <div className="rounded-2xl bg-surface">
          {q !== "" || budget !== "" ? (
            <EmptyState
              title="没有符合条件的模型"
              description="请调整搜索关键词或预算筛选，查看全部可调用模型。"
              action={
                <Button size="sm" variant="secondary" onPress={clearFilters}>
                  清除筛选
                </Button>
              }
            />
          ) : (
            <EmptyState
              title="暂无可调用模型"
              description="当前没有可调用的模型，请稍后重试或联系组织管理员。"
            />
          )}
        </div>
      ) : (
        <div
          data-testid="models-grid"
          className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3"
        >
          {models.map((model) => (
            <ModelCard key={model.id} model={model} />
          ))}
        </div>
      )}

      <Pagination
        totalPages={pager.totalPages}
        page={pager.page}
        onPageChange={(next) =>
          navigate({ cursor: serializeCursorTrail(pager.pageTrails[next - 1] ?? []) })
        }
        ariaLabel="模型列表分页"
      />
    </div>
  );
}

function SortToggle({
  sort,
  onChange,
}: {
  sort: ModelsSort;
  onChange: (next: ModelsSort) => void;
}) {
  const options: { value: ModelsSort; label: string }[] = [
    { value: "price", label: "按价格" },
    { value: "name", label: "按名称" },
  ];
  return (
    <div
      role="group"
      aria-label="排序方式"
      className="inline-flex h-9 items-center gap-0.5 rounded-full bg-default px-1"
    >
      <span className="pl-1.5 pr-1 text-xs text-muted">排序</span>
      {options.map((option) => {
        const active = option.value === sort;
        return (
          <button
            key={option.value}
            type="button"
            aria-pressed={active}
            onClick={() => {
              if (!active) onChange(option.value);
            }}
            className={cn(
              "h-8 rounded-full px-3 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-focus",
              active ? "bg-surface text-accent" : "text-foreground hover:text-accent",
            )}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}

function ModelCard({ model }: { model: ModelItem }) {
  const badge = priceBadge(model);
  const rows = modelPriceRows(model);
  const priced = hasCurrentPrice(model);
  const modalities = model.modalities ?? [];
  return (
    <Card role="group" aria-label={model.model_name} className="flex flex-col gap-3 p-4">
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="truncate font-mono text-sm font-semibold text-foreground">
            {model.model_name}
          </p>
          <p className="mt-0.5 text-xs text-muted">{model.provider}</p>
        </div>
        <div className="flex shrink-0 flex-wrap items-center justify-end gap-1.5">
          {model.status === "deprecated" ? (
            <StatusChip label="已弃用" tone="warning" />
          ) : null}
          <Chip
            color={badge.tone === "default" ? "default" : badge.tone}
            size="sm"
            variant="soft"
            data-testid="price-badge"
            className="whitespace-nowrap"
          >
            <Chip.Label className="whitespace-nowrap">{badge.label}</Chip.Label>
          </Chip>
        </div>
      </div>

      {priced ? (
        <dl className="flex flex-col gap-1.5 rounded-xl bg-default px-3 py-2 text-sm">
          <div className="grid grid-cols-[2.5rem_minmax(0,1fr)_minmax(0,1.2fr)] items-center gap-2 text-xs text-muted">
            <dt>分项</dt>
            <dd className="text-right">原价（USD /M）</dd>
            <dd className="text-right">折后价（pt /M）</dd>
          </div>
          {rows.map((row) => (
            <div
              key={row.key}
              className="grid grid-cols-[2.5rem_minmax(0,1fr)_minmax(0,1.2fr)] items-center gap-2"
            >
              <dt className="text-muted">{row.label}</dt>
              <dd className="text-right tabular-nums text-foreground">
                {formatUsdPerM(row.usd)}
              </dd>
              <dd
                className={cn(
                  "text-right font-medium tabular-nums",
                  badge.tone === "accent" ? "text-accent" : "text-foreground",
                )}
              >
                {formatPtPerM(row.pt)}
              </dd>
            </div>
          ))}
        </dl>
      ) : (
        <div className="rounded-xl bg-default px-3 py-2 text-sm text-muted">暂无生效价格</div>
      )}

      <dl className="grid grid-cols-2 gap-x-3 gap-y-1.5 text-sm">
        <div className="flex flex-col">
          <dt className="text-xs text-muted">上下文</dt>
          <dd className="tabular-nums text-foreground">{formatTokens(model.context_window)}</dd>
        </div>
        <div className="flex flex-col">
          <dt className="text-xs text-muted">最大输出</dt>
          <dd className="tabular-nums text-foreground">{formatTokens(model.max_output_tokens)}</dd>
        </div>
      </dl>

      <div className="flex items-center gap-2">
        <span className="text-xs text-muted">模态</span>
        <div className="flex flex-wrap gap-1">
          {modalities.map((modality) => (
            <Chip key={modality} size="sm" variant="tertiary" className="whitespace-nowrap">
              <Chip.Label>{modalityLabel(modality)}</Chip.Label>
            </Chip>
          ))}
        </div>
      </div>
    </Card>
  );
}
