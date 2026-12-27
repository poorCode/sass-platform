"use client";

import { useMemo, useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card, Table, Tabs, cn } from "@heroui/react";
import { ChartLegend, MultiLineChart, VerticalBarChart } from "@/components/charts";
import { ConsoleErrorCard, RetryButton } from "@/components/console";
import {
  ClearFiltersButton,
  DateRangeField,
  EmptyState,
  FilterCapsule,
  Kpi,
  TitledCard,
  showErrorToast,
} from "@/components/ui";
import { formatTokens } from "@/lib/format";
import {
  PERSONAL_USAGE_RANGES,
  buildPersonalChart,
  buildPersonalModelRows,
  buildPersonalMonthKpis,
  buildPersonalPageHref,
  defaultPersonalGranularity,
  fillPersonalBuckets,
  formatPersonalPt,
  personalBucketAxisLabel,
  personalChartTitle,
  personalRangeSpansDays,
  validatePersonalCustomRange,
  type PersonalGranularity,
  type PersonalUsageRange,
} from "@/lib/personalUsageModel";
import type { PersonalQuotaResp, PersonalUsageResp } from "@/lib/consoleTypes";

const GRANULARITY_OPTIONS = [
  { value: "hour", label: "小时" },
  { value: "day", label: "天" },
];

function ticksFor(max: number): number[] {
  if (max <= 0) return [0, 1];
  const rawStep = max / 4;
  const magnitude = 10 ** Math.floor(Math.log10(rawStep));
  const step = Math.max(1, Math.ceil(rawStep / magnitude) * magnitude);
  const ticks: number[] = [];
  for (let v = 0; v < max + step; v += step) {
    ticks.push(v);
    if (ticks.length > 6) break;
  }
  return ticks;
}

type ChartMode = "total" | "model";

/** 总量 / 按模型 segmented toggle used as a chart's header action. */
function ChartModeToggle({
  value,
  onChange,
  ariaLabel,
}: {
  value: ChartMode;
  onChange: (value: ChartMode) => void;
  ariaLabel: string;
}) {
  return (
    <div className="inline-flex rounded-lg bg-default p-0.5" role="group" aria-label={ariaLabel}>
      {(
        [
          { value: "total", label: "总量" },
          { value: "model", label: "按模型" },
        ] as const
      ).map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={value === option.value}
          onClick={() => onChange(option.value)}
          className={cn(
            "h-7 rounded-md px-2.5 text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-focus",
            value === option.value ? "bg-surface text-foreground" : "text-muted",
          )}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}

type ChartCardProps = {
  metric: "pt" | "tokens";
  title: string;
  usage: PersonalUsageResp;
  buckets: ReturnType<typeof fillPersonalBuckets>;
  granularity: PersonalGranularity;
  mode: ChartMode;
  onModeChange: (mode: ChartMode) => void;
  modelOrder: readonly string[];
  testId: string;
};

/**
 * One of the two 用量与花费 chart cards (花费 / Tokens) with its own
 * 「总量 / 按模型」 toggle, a summary line and a hover tooltip formatted in
 * pt / token units.
 */
function UsageChartCard({
  metric,
  title,
  usage,
  buckets,
  granularity,
  mode,
  onModeChange,
  modelOrder,
  testId,
}: ChartCardProps) {
  const withDate = granularity === "hour" && personalRangeSpansDays(usage.from, usage.to);
  const chart = useMemo(
    () =>
      buildPersonalChart({
        buckets,
        metric,
        mode,
        granularity,
        withDate,
        modelOrder,
      }),
    [buckets, metric, mode, granularity, withDate, modelOrder],
  );
  const isPt = metric === "pt";
  const formatValue = (v: number | string) =>
    isPt ? formatPersonalPt(Number(v)) : formatTokens(Number(v));
  const yTicks = ticksFor(chart.max);
  const hasData = usage.buckets.length > 0;
  const summary = isPt
    ? `本区间花费为 ${formatPersonalPt(usage.totals.pt_micro)}`
    : `区间合计 ${formatTokens(usage.totals.total_tokens)} tokens`;
  const tooltipFooter = {
    label: "区间合计",
    value: isPt
      ? formatPersonalPt(usage.totals.pt_micro)
      : `${formatTokens(usage.totals.total_tokens)} tokens`,
  };

  return (
    <TitledCard
      title={title}
      data-testid={testId}
      headerAction={
        <ChartModeToggle
          value={mode}
          onChange={onModeChange}
          ariaLabel={`${isPt ? "花费" : "Tokens"}图表模式`}
        />
      }
    >
      <Card.Content className="flex flex-col gap-3">
        <p data-testid={`${testId}-summary`} className="text-xs text-muted">
          {summary}
          {mode === "model" ? " · 按模型分组明细" : ""}
        </p>
        {!hasData ? (
          <EmptyState
            title="所选范围内暂无用量"
            description="调整时间范围或完成一次个人 API Key 调用后再查看。"
          />
        ) : mode === "total" ? (
          <VerticalBarChart
            data={chart.data}
            categoryKey="label"
            valueKey="total"
            name={isPt ? "花费" : "Tokens"}
            color={chart.series[0]?.color ?? "var(--chart-2)"}
            yTicks={yTicks}
            yTickFormatter={(v) => (isPt ? formatPersonalPt(v) : formatTokens(v))}
            valueFormatter={formatValue}
            tooltipFooter={tooltipFooter}
            height={220}
            ariaLabel={title}
          />
        ) : (
          <>
            <MultiLineChart
              data={chart.data}
              categoryKey="label"
              series={chart.series}
              yTicks={yTicks}
              yTickFormatter={(v) => (isPt ? formatPersonalPt(v) : formatTokens(v))}
              valueFormatter={formatValue}
              tooltipFooter={tooltipFooter}
              height={220}
              ariaLabel={title}
            />
            <ChartLegend items={chart.legend} dataSlot={`${testId}-legend`} />
          </>
        )}
      </Card.Content>
    </TitledCard>
  );
}

/** 按模型细分 table: model, requests, tokens, cache hit rate, pt, share bar. */
function ModelBreakdownTable({
  usage,
  onSelectModel,
}: {
  usage: PersonalUsageResp;
  onSelectModel: (modelId: string) => void;
}) {
  const rows = useMemo(() => buildPersonalModelRows(usage.by_model), [usage.by_model]);
  return (
    <>
      <h2 className="text-base font-semibold leading-6 text-foreground">按模型细分</h2>
      {rows.length === 0 ? (
        <div className="rounded-2xl bg-surface">
          <EmptyState
            title="暂无模型用量"
            description="所选范围内没有模型调用记录。"
          />
        </div>
      ) : (
        <Table role="group" aria-label="按模型细分 table">
          <Table.ScrollContainer role="group" aria-label="按模型细分 table scroller">
            <Table.Content
              aria-label="按模型细分"
              className="min-w-[760px]"
              onRowAction={(key) => onSelectModel(String(key))}
            >
              <Table.Header>
                <Table.Column isRowHeader>模型</Table.Column>
                <Table.Column>请求数</Table.Column>
                <Table.Column>TOKENS</Table.Column>
                <Table.Column>缓存命中</Table.Column>
                <Table.Column>花费 pt</Table.Column>
                <Table.Column className="w-[180px]">占比</Table.Column>
              </Table.Header>
              <Table.Body>
                {usage.by_model.map((row, index) => {
                  const display = rows[index];
                  return (
                    <Table.Row
                      key={row.model_id}
                      id={row.model_id}
                      className="cursor-pointer"
                    >
                      <Table.Cell>
                        <span className="flex items-center gap-2">
                          <span
                            aria-hidden="true"
                            data-testid={`personal-model-dot-${row.model_id}`}
                            className="size-2.5 shrink-0 rounded-full"
                            style={{ backgroundColor: display.color }}
                          />
                          <button
                            type="button"
                            data-testid={`personal-model-link-${row.model_id}`}
                            className="text-left font-medium text-foreground underline-offset-4 hover:underline focus-visible:ring-2 focus-visible:ring-focus"
                            onClick={(event) => {
                              event.stopPropagation();
                              onSelectModel(row.model_id);
                            }}
                          >
                            {display.modelName}
                          </button>
                        </span>
                      </Table.Cell>
                      <Table.Cell className="tabular-nums">{display.requestsText}</Table.Cell>
                      <Table.Cell className="tabular-nums">{display.tokensText}</Table.Cell>
                      <Table.Cell className="tabular-nums">{display.cacheHitText}</Table.Cell>
                      <Table.Cell className="tabular-nums">{display.ptText}</Table.Cell>
                      <Table.Cell>
                        <span className="flex items-center gap-2">
                          <span
                            aria-hidden="true"
                            className="h-1.5 w-20 overflow-hidden rounded-full bg-default"
                          >
                            <span
                              data-testid={`personal-model-share-${row.model_id}`}
                              className="block h-full rounded-full"
                              style={{
                                width: `${display.sharePercent}%`,
                                backgroundColor: display.color,
                              }}
                            />
                          </span>
                          <span className="tabular-nums text-sm text-muted">
                            {display.shareText}
                          </span>
                        </span>
                      </Table.Cell>
                    </Table.Row>
                  );
                })}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      )}
    </>
  );
}

/**
 * Single-model daily trend sub-view (`?model=<id>` deep link): the same
 * endpoint with the model filter + day granularity, with a clear action that
 * returns to the aggregate view.
 */
function ModelTrendView({
  usage,
  modelName,
  granularity,
  onClear,
}: {
  usage: PersonalUsageResp;
  modelName: string;
  granularity: PersonalGranularity;
  onClear: () => void;
}) {
  const filled = useMemo(
    () => fillPersonalBuckets(usage.buckets, usage.from, usage.to, granularity),
    [usage, granularity],
  );
  const labels = filled.map((b) => personalBucketAxisLabel(b.bucket_start, granularity, false));
  const ptData = filled.map((b, i) => ({ label: labels[i], value: b.pt_micro }));
  const tokenData = filled.map((b, i) => ({ label: labels[i], value: b.total_tokens }));
  const ptMax = ptData.reduce((acc, row) => Math.max(acc, row.value), 0);
  const tokenMax = tokenData.reduce((acc, row) => Math.max(acc, row.value), 0);
  const hasData = usage.buckets.length > 0;
  const unitLabel = granularity === "hour" ? "按小时" : "按天";

  return (
    <div
      data-testid="personal-model-trend"
      className="flex flex-col gap-3 rounded-2xl border border-separator bg-surface p-4"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-col gap-0.5">
          <h3 className="text-sm font-semibold text-foreground" data-testid="personal-model-trend-title">
            {`${modelName} 趋势（${unitLabel}）`}
          </h3>
          <p className="text-xs text-muted" data-testid="personal-model-trend-summary">
            {`共 ${formatTokens(usage.totals.requests)} 次请求 · ${formatTokens(usage.totals.total_tokens)} tokens · ${formatPersonalPt(usage.totals.pt_micro)}`}
          </p>
        </div>
        <Button size="sm" variant="secondary" onPress={onClear}>
          清除模型选择
        </Button>
      </div>
      {!hasData ? (
        <EmptyState
          title="暂无趋势数据"
          description="所选范围内该模型没有调用记录。"
        />
      ) : (
        <div className="grid grid-cols-1 gap-3 lg:grid-cols-2">
          <TitledCard title={`${modelName} 花费（${unitLabel}）`} data-testid="personal-trend-pt-card">
            <Card.Content>
              <VerticalBarChart
                data={ptData}
                categoryKey="label"
                valueKey="value"
                name="花费"
                color="var(--chart-2)"
                yTicks={ticksFor(ptMax)}
                yTickFormatter={(v) => formatPersonalPt(v)}
                valueFormatter={(v) => formatPersonalPt(Number(v))}
                height={200}
                ariaLabel={`${modelName} 花费趋势`}
              />
            </Card.Content>
          </TitledCard>
          <TitledCard title={`${modelName} Tokens（${unitLabel}）`} data-testid="personal-trend-tokens-card">
            <Card.Content>
              <VerticalBarChart
                data={tokenData}
                categoryKey="label"
                valueKey="value"
                name="Tokens"
                color="var(--chart-3)"
                yTicks={ticksFor(tokenMax)}
                yTickFormatter={(v) => formatTokens(v)}
                valueFormatter={(v) => formatTokens(Number(v))}
                height={200}
                ariaLabel={`${modelName} Tokens 趋势`}
              />
            </Card.Content>
          </TitledCard>
        </div>
      )}
    </div>
  );
}

/** 本月 KPI row: 本月请求、本月 Tokens、本月花费 pt、覆盖模型数. */
export function PersonalMonthKpis({ quota }: { quota: PersonalQuotaResp }) {
  const kpis = useMemo(() => buildPersonalMonthKpis(quota), [quota]);
  return (
    <div
      data-testid="personal-kpi-grid"
      className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4"
    >
      <Kpi title="本月请求" value={kpis.requestsText} description={kpis.sinceText} />
      <Kpi title="本月 Tokens" value={kpis.tokensText} description={kpis.sinceText} />
      <Kpi title="本月花费 pt" value={kpis.ptText} description={kpis.sinceText} />
      <Kpi title="覆盖模型数" value={kpis.coveredModelsText} description={kpis.sinceText} />
    </div>
  );
}

export function PersonalUsageSection({
  quota,
  usage,
  usageError,
  range,
  customFrom,
  customTo,
  granularity,
  granularityExplicit,
  modelFilter,
  from,
  to,
}: {
  quota: PersonalQuotaResp;
  usage: PersonalUsageResp | null;
  usageError: { message: string; requestId: string | null } | null;
  range: PersonalUsageRange;
  customFrom: string;
  customTo: string;
  granularity: PersonalGranularity;
  /** True when `?granularity=` is present in the URL (not only implied by a
   * `?model=` deep link's day default). */
  granularityExplicit: boolean;
  modelFilter: string;
  from: string;
  to: string;
}) {
  const router = useRouter();
  // Independent 总量 / 按模型 toggles for the two chart cards.
  const [ptMode, setPtMode] = useState<ChartMode>("total");
  const [tokensMode, setTokensMode] = useState<ChartMode>("total");
  const [customFromValue, setCustomFromValue] = useState(customFrom || from);
  const [customToValue, setCustomToValue] = useState(customTo || to);
  const [customError, setCustomError] = useState<string | null>(null);

  const buckets = useMemo(
    () => (usage ? fillPersonalBuckets(usage.buckets, usage.from, usage.to, granularity) : []),
    [usage, granularity],
  );
  const modelOrder = useMemo(
    () => (usage ? usage.by_model.map((row) => row.model_id) : []),
    [usage],
  );
  const selectedModelRow = useMemo(
    () => (usage ? usage.by_model.find((row) => row.model_id === modelFilter) ?? null : null),
    [usage, modelFilter],
  );
  const selectedModelName = selectedModelRow?.model_name || modelFilter;
  // Active filters: a model filter or a non-default granularity (the range
  // Tabs are a view selector, not a removable filter; mirror /usage).
  const filtersActive = Boolean(modelFilter) || granularity !== defaultPersonalGranularity(range);

  const navigate = (updates: {
    range?: PersonalUsageRange;
    granularity?: PersonalGranularity;
    from?: string;
    to?: string;
    model?: string;
  }) => {
    const nextRange = updates.range ?? range;
    // Switching preset resets to its default granularity; an explicit
    // granularity in the same action wins.
    const nextGranularity = updates.granularity ?? (updates.range ? undefined : granularity);
    const nextFrom = nextRange === "custom" ? updates.from ?? (customFrom || from) : undefined;
    const nextTo = nextRange === "custom" ? updates.to ?? (customTo || to) : undefined;
    router.push(
      buildPersonalPageHref({
        range: nextRange,
        granularity: nextGranularity,
        from: nextFrom,
        to: nextTo,
        model: updates.model ?? modelFilter,
      }),
    );
  };

  const clearModel = () => {
    // A ?model= deep link defaults to day granularity; clearing the model
    // drops that implied granularity unless the user set it explicitly.
    navigate({
      model: "",
      ...(granularityExplicit ? {} : { granularity: defaultPersonalGranularity(range) }),
    });
  };

  const applyCustom = () => {
    const failure = validatePersonalCustomRange(customFromValue, customToValue);
    if (failure) {
      showErrorToast(failure);
      setCustomError(failure);
      return;
    }
    setCustomError(null);
    navigate({ range: "custom", from: customFromValue, to: customToValue });
  };

  return (
    <div className="flex flex-col gap-4" data-testid="personal-usage-section">
      <PersonalMonthKpis quota={quota} />

      <div className="flex flex-col gap-1">
        <h2 className="text-base font-semibold leading-6 text-foreground">用量与花费</h2>
        <p className="text-xs text-muted">仅统计你的个人 API Key 调用；最多可查过去 30 天。</p>
      </div>

      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Tabs
            aria-label="用量时间范围"
            variant="secondary"
            className="max-w-full min-w-0"
            selectedKey={range}
            onSelectionChange={(key) => {
              const next = String(key) as PersonalUsageRange;
              if (next === "custom") {
                setCustomFromValue(customFrom || from);
                setCustomToValue(customTo || to);
                setCustomError(null);
                navigate({ range: "custom" });
              } else {
                navigate({ range: next });
              }
            }}
          >
            <Tabs.ListContainer className="max-w-full">
              <Tabs.List aria-label="用量时间范围" className="w-max min-w-0">
                {PERSONAL_USAGE_RANGES.map((option) => (
                  <Tabs.Tab
                    key={option.value}
                    id={option.value}
                    className="w-auto whitespace-nowrap"
                  >
                    {option.label}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                ))}
              </Tabs.List>
            </Tabs.ListContainer>
          </Tabs>
          <FilterCapsule
            name="粒度"
            ariaLabel="用量粒度"
            value={granularity}
            options={GRANULARITY_OPTIONS}
            active={granularity !== defaultPersonalGranularity(range)}
            onChange={(next) => navigate({ granularity: next === "hour" ? "hour" : "day" })}
          />
          {filtersActive ? (
            <ClearFiltersButton
              onClear={() => navigate({ model: "", granularity: defaultPersonalGranularity(range) })}
            />
          ) : null}
        </div>

        {range === "custom" ? (
          <div className="flex flex-wrap items-end gap-3">
            <DateRangeField
              from={customFromValue}
              to={customToValue}
              onChange={({ from: nextFrom, to: nextTo }) => {
                setCustomFromValue(nextFrom);
                setCustomToValue(nextTo);
                if (customError) setCustomError(null);
              }}
              error={customError}
            />
            <Button size="sm" onPress={applyCustom}>
              应用
            </Button>
            <p className="text-xs text-muted">最多可查过去 30 天。</p>
          </div>
        ) : null}
      </div>

      {usageError ? (
        <div className="flex flex-col gap-2">
          <ConsoleErrorCard message={usageError.message} requestId={usageError.requestId} />
          <div>
            <RetryButton />
          </div>
        </div>
      ) : null}

      {usage && modelFilter ? (
        <ModelTrendView
          usage={usage}
          modelName={selectedModelName}
          granularity={granularity}
          onClear={clearModel}
        />
      ) : null}

      {usage && !modelFilter ? (
        <>
          <div data-testid="personal-chart-grid" className="grid grid-cols-1 gap-3 lg:grid-cols-2">
            <UsageChartCard
              metric="pt"
              title={personalChartTitle("pt", range, granularity)}
              usage={usage}
              buckets={buckets}
              granularity={granularity}
              mode={ptMode}
              onModeChange={setPtMode}
              modelOrder={modelOrder}
              testId="personal-pt-chart"
            />
            <UsageChartCard
              metric="tokens"
              title={personalChartTitle("tokens", range, granularity)}
              usage={usage}
              buckets={buckets}
              granularity={granularity}
              mode={tokensMode}
              onModeChange={setTokensMode}
              modelOrder={modelOrder}
              testId="personal-tokens-chart"
            />
          </div>

          <ModelBreakdownTable
            usage={usage}
            onSelectModel={(modelId) => {
              if (modelFilter === modelId) {
                clearModel();
                return;
              }
              // Clicking a model row opens the ?model=<id> single-model trend
              // deep link while keeping the user's selected range: the page
              // already defaults a ?model= deep link to day granularity.
              navigate({ model: modelId });
            }}
          />
        </>
      ) : null}
    </div>
  );
}
