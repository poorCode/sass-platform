"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card, Table, Tabs } from "@heroui/react";
import { HorizontalBarChart, MultiLineChart } from "@/components/charts";
import { ConsoleErrorCard, useConsoleAction } from "@/components/console";
import {
  ClearFiltersButton,
  DateRangeField,
  EmptyState,
  FilterCapsule,
  Kpi,
  Spinner,
  TitledCard,
  showErrorToast,
  showSuccessToast,
} from "@/components/ui";
import { useSession } from "@/components/session/SessionProvider";
import { requestJson } from "@/lib/api";
import { buildQueryString } from "@/lib/query";
import { formatPercent, formatTime, formatTokens } from "@/lib/format";
import {
  USAGE_RANGES,
  rankUsageByModel,
  resolveExportStatus,
  usageExportExpiresNote,
  usageTotals,
  buildUsageSeries,
  validateDateRange,
  type UsageRange,
  type UsageResp,
} from "@/lib/consoleModel";
import { newRequestId } from "@/lib/requestId";
import type { ExportJobResp } from "@/lib/consoleTypes";

type Option = { id: string; name: string };

const CHART_COLOR = "var(--chart-2)";

function shortBucketLabel(bucket: string, granularity: string): string {
  const date = new Date(bucket);
  if (Number.isNaN(date.getTime())) return bucket;
  const shifted = new Date(date.getTime() + 8 * 60 * 60 * 1000);
  const month = String(shifted.getUTCMonth() + 1).padStart(2, "0");
  const day = String(shifted.getUTCDate()).padStart(2, "0");
  if (granularity === "hour") {
    const hour = String(shifted.getUTCHours()).padStart(2, "0");
    return `${month}-${day} ${hour}:00`;
  }
  return `${month}-${day}`;
}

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

const GRANULARITY_OPTIONS = [
  { value: "hour", label: "小时" },
  { value: "day", label: "天" },
];

export function UsageManager({
  project,
  keys,
  models,
  range,
  customFrom,
  customTo,
  granularity,
  keyFilter,
  modelFilter,
  from,
  to,
  usage,
  usageError,
  errorRate,
}: {
  project: { id: string; name: string } | null;
  keys: Option[];
  models: Option[];
  range: UsageRange;
  customFrom: string;
  customTo: string;
  granularity: string;
  keyFilter: string;
  modelFilter: string;
  from: string;
  to: string;
  usage: UsageResp | null;
  usageError: { message: string; requestId: string | null } | null;
  errorRate: number | null;
}) {
  const router = useRouter();
  const buckets = useMemo(() => usage?.buckets ?? [], [usage]);
  const totals = useMemo(() => usageTotals(buckets), [buckets]);
  const series = useMemo(() => buildUsageSeries(buckets), [buckets]);
  const ranking = useMemo(() => rankUsageByModel(buckets).slice(0, 6), [buckets]);

  const [metric, setMetric] = useState<"requests" | "tokens">("requests");
  // Draft bounds for the custom range picker (UTC strings, seeded from the URL).
  const [customFromValue, setCustomFromValue] = useState(customFrom);
  const [customToValue, setCustomToValue] = useState(customTo);
  const [customError, setCustomError] = useState<string | null>(null);

  const navigate = (updates: {
    range?: string;
    granularity?: string;
    key?: string;
    model?: string;
    from?: string;
    to?: string;
  }) => {
    const nextRange = updates.range ?? range;
    const queryRange: string = nextRange;
    // A custom range keeps its current UTC bounds unless new ones are passed;
    // presets are expressed by `range` alone (the page computes the bounds).
    const keptFrom = customFrom || from;
    const keptTo = customTo || to;
    const nextFrom = nextRange === "custom" ? (updates.from ?? keptFrom) : "";
    const nextTo = nextRange === "custom" ? (updates.to ?? keptTo) : "";
    const next = buildQueryString({
      project: project?.id ?? "",
      range: queryRange === "7d" ? "" : queryRange,
      granularity: (updates.granularity ?? granularity) === "day" ? "" : (updates.granularity ?? granularity),
      key: updates.key ?? keyFilter,
      model: updates.model ?? modelFilter,
      from: nextFrom,
      to: nextTo,
    });
    router.push(next ? `/usage?${next}` : "/usage");
  };

  const applyCustom = () => {
    const failure = validateDateRange(customFromValue, customToValue, { maxDays: 366 });
    if (failure) {
      showErrorToast(failure);
      setCustomError(failure);
      return;
    }
    setCustomError(null);
    navigate({ range: "custom", from: customFromValue, to: customToValue });
  };

  const filtersActive = Boolean(keyFilter || modelFilter || granularity !== "day");
  const clearFilters = () => {
    navigate({ key: "", model: "", granularity: "day" });
  };

  const chartData = useMemo(
    () =>
      series.map((point) => ({
        label: shortBucketLabel(point.bucket, granularity),
        value: metric === "requests" ? point.requests : point.total_tokens,
      })),
    [series, metric, granularity],
  );
  const yTicks = ticksFor(chartData.reduce((acc, row) => Math.max(acc, row.value), 0));

  const rankingData = useMemo(
    () =>
      ranking.map((row) => ({
        name: row.name,
        tokens: row.total_tokens,
      })),
    [ranking],
  );
  const rankingTicks = ticksFor(rankingData.reduce((acc, row) => Math.max(acc, row.tokens), 0));

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-sm text-muted">
          {project ? (
            <>
              当前项目：<span className="font-medium text-foreground">{project.name}</span>
            </>
          ) : (
            "尚未选择项目"
          )}
          {" · "}
          <span data-testid="usage-range-hint">
            {formatTime(from)} ~ {formatTime(to)}（UTC 时间范围 {from} ~ {to}）
          </span>
        </p>
        <ExportButton
          projectId={project?.id ?? ""}
          granularity={granularity}
          keyFilter={keyFilter}
          modelFilter={modelFilter}
          from={from}
          to={to}
        />
      </div>

      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Tabs
            aria-label="时间范围"
            variant="secondary"
            className="max-w-full min-w-0"
            selectedKey={range}
            onSelectionChange={(key) => {
              const next = String(key);
              if (next === "custom") {
                // Selecting 自定义 keeps the picker visible and seeds it from
                // the URL (or the current range bounds) without navigating.
                setCustomFromValue(customFrom || from);
                setCustomToValue(customTo || to);
                setCustomError(null);
                navigate({ range: "custom", from: customFrom || from, to: customTo || to });
              } else {
                navigate({ range: next });
              }
            }}
          >
            <Tabs.ListContainer className="max-w-full">
              <Tabs.List aria-label="时间范围" className="w-max min-w-0">
                {USAGE_RANGES.map((option) => (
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
            ariaLabel="粒度"
            value={granularity}
            options={GRANULARITY_OPTIONS}
            active={granularity !== "day"}
            onChange={(next) => navigate({ granularity: next })}
          />
          <FilterCapsule
            name="API Key"
            ariaLabel="Key 筛选"
            value={keyFilter}
            allLabel="全部 Key"
            options={keys.map((k) => ({ value: k.id, label: k.name }))}
            onChange={(next) => navigate({ key: next })}
          />
          <FilterCapsule
            name="模型"
            ariaLabel="模型筛选"
            value={modelFilter}
            allLabel="全部模型"
            options={models.map((m) => ({ value: m.id, label: m.name }))}
            onChange={(next) => navigate({ model: next })}
          />
          {filtersActive ? <ClearFiltersButton onClear={clearFilters} /> : null}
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
            <p className="text-xs text-muted">自定义范围最长 366 天。</p>
          </div>
        ) : null}
      </div>

      {usageError ? <ConsoleErrorCard message={usageError.message} requestId={usageError.requestId} /> : null}

      <div
        data-testid="usage-kpi-grid"
        className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4"
      >
        <Kpi title="请求数" value={formatTokens(totals.requests)} />
        <Kpi
          title="Token（输入 / 输出 / 缓存）"
          value={`${formatTokens(totals.input_tokens)} / ${formatTokens(totals.output_tokens)} / ${formatTokens(totals.cache_read_tokens)}`}
        />
        <Kpi title="Token 总量" value={formatTokens(totals.total_tokens)} />
        <Kpi title="错误率" value={errorRate === null ? "—" : formatPercent(errorRate)} />
      </div>

      <div data-testid="usage-chart-grid" className="grid grid-cols-1 gap-3 lg:grid-cols-2">
        <TitledCard
          title="用量趋势"
          headerAction={
            <div className="inline-flex rounded-lg bg-default p-0.5" role="group" aria-label="趋势指标">
              {(
                [
                  { value: "requests", label: "请求数" },
                  { value: "tokens", label: "Token" },
                ] as const
              ).map((option) => (
                <button
                  key={option.value}
                  type="button"
                  aria-pressed={metric === option.value}
                  onClick={() => setMetric(option.value)}
                  className={
                    metric === option.value
                      ? "h-7 rounded-md bg-surface px-2.5 text-xs font-medium text-foreground"
                      : "h-7 rounded-md px-2.5 text-xs font-medium text-muted"
                  }
                >
                  {option.label}
                </button>
              ))}
            </div>
          }
        >
          <Card.Content>
            {chartData.length === 0 ? (
              <EmptyState
                title="所选范围内暂无用量"
                description="调整时间范围、粒度或筛选条件，或完成一次调用后再查看。"
              />
            ) : (
              <MultiLineChart
                data={chartData}
                categoryKey="label"
                series={[
                  {
                    key: "value",
                    name: metric === "requests" ? "请求数" : "Token 总量",
                    color: CHART_COLOR,
                  },
                ]}
                yTicks={yTicks}
                xTicks={
                  chartData.length > 8
                    ? chartData
                        .filter((_, i) => i % Math.ceil(chartData.length / 6) === 0 || i === chartData.length - 1)
                        .map((r) => r.label)
                    : undefined
                }
                yTickFormatter={(v) => formatTokens(v)}
                height={220}
                ariaLabel="用量趋势图"
              />
            )}
          </Card.Content>
        </TitledCard>

        <TitledCard title="按模型排行（Token 总量）">
          <Card.Content>
            {rankingData.length === 0 ? (
              <EmptyState
                title="暂无模型排行"
                description="所选范围内没有模型用量。"
              />
            ) : (
              <HorizontalBarChart
                data={rankingData}
                categoryKey="name"
                valueKey="tokens"
                name="Token 总量"
                color={CHART_COLOR}
                xTicks={rankingTicks}
                xTickFormatter={(v) => formatTokens(v)}
                yAxisWidth={96}
                height={Math.max(180, rankingData.length * 36)}
                ariaLabel="模型用量排行"
              />
            )}
          </Card.Content>
        </TitledCard>
      </div>

      <TitledCard title={`用量明细（${buckets.length} 条）`}>
        {buckets.length === 0 ? (
          <Card.Content>
            <EmptyState
              title="暂无明细数据"
              description="当前筛选条件下没有用量桶记录。"
            />
          </Card.Content>
        ) : (
          <Card.Content className="px-0 pb-0">
            <Table role="group" aria-label="用量明细 table">
              <Table.ScrollContainer role="group" aria-label="用量明细 table scroller">
                <Table.Content aria-label="用量明细" className="min-w-[980px]">
                  <Table.Header>
                    <Table.Column isRowHeader>时间桶（UTC）</Table.Column>
                    <Table.Column>维度值</Table.Column>
                    <Table.Column>请求数</Table.Column>
                    <Table.Column>输入 tokens</Table.Column>
                    <Table.Column>输出 tokens</Table.Column>
                    <Table.Column>缓存读取 tokens</Table.Column>
                    <Table.Column>总 tokens</Table.Column>
                    <Table.Column>中断请求</Table.Column>
                    <Table.Column>估算事件</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {buckets.map((bucket, index) => (
                      <Table.Row
                        key={`${bucket.bucket_start}:${bucket.dimension_value}:${index}`}
                        id={`${bucket.bucket_start}:${bucket.dimension_value}:${index}`}
                      >
                        <Table.Cell className="text-sm text-muted">
                          {formatTime(bucket.bucket_start)}
                        </Table.Cell>
                        <Table.Cell className="font-mono text-xs">
                          {bucket.dimension_value || bucket.model_id || bucket.api_key_id || bucket.project_id || "—"}
                        </Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.requests)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.input_tokens)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.output_tokens)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.cache_read_tokens)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.total_tokens)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.interrupted_requests)}</Table.Cell>
                        <Table.Cell className="tabular-nums">{formatTokens(bucket.estimated_events)}</Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          </Card.Content>
        )}
      </TitledCard>
    </div>
  );
}

// ---------------------------------------------------------------------------
// Async CSV export (POST /usage/exports → poll GET /usage/exports/:id)
// ---------------------------------------------------------------------------

function ExportButton({
  projectId,
  granularity,
  keyFilter,
  modelFilter,
  from,
  to,
}: {
  projectId: string;
  granularity: string;
  keyFilter: string;
  modelFilter: string;
  from: string;
  to: string;
}) {
  const { csrfToken } = useSession();
  const action = useConsoleAction();
  const [job, setJob] = useState<ExportJobResp | null>(null);
  const timer = useRef<ReturnType<typeof setInterval> | null>(null);

  const stopPolling = () => {
    if (timer.current) {
      clearInterval(timer.current);
      timer.current = null;
    }
  };

  useEffect(() => stopPolling, []);

  const poll = (id: string) => {
    stopPolling();
    timer.current = setInterval(() => {
      requestJson<ExportJobResp>(`/usage/exports/${encodeURIComponent(id)}`)
        .then((next) => {
          setJob(next);
          const status = resolveExportStatus(next.status);
          if (status.terminal) {
            stopPolling();
            if (status.done) {
              showSuccessToast("CSV 导出已完成");
            } else if (status.failed) {
              showErrorToast(next.error ? `导出失败：${next.error}` : "CSV 导出失败");
            }
          }
        })
        .catch((err: unknown) => {
          stopPolling();
          showErrorToast(err instanceof Error ? err.message : "查询导出状态失败");
        });
    }, 1000);
  };

  const start = async () => {
    await action.run(async () => {
      const body: Record<string, string> = { granularity, from, to };
      if (projectId) body.project = projectId;
      if (keyFilter) body.key = keyFilter;
      if (modelFilter) body.model = modelFilter;
      const created = await requestJson<ExportJobResp>("/usage/exports", {
        method: "POST",
        csrfToken,
        requestId: newRequestId(),
        body,
        // The handler accepts an Idempotency-Key so a retried submission
        // returns the same export job instead of creating a duplicate.
        headers: { "Idempotency-Key": newRequestId() },
      });
      setJob(created);
      showSuccessToast("CSV 导出任务已提交");
      if (!resolveExportStatus(created.status).terminal) {
        poll(created.id);
      }
    });
  };

  const status = job ? resolveExportStatus(job.status) : null;

  return (
    <div className="flex flex-wrap items-center gap-2" data-testid="usage-export">
      <Button size="sm" variant="secondary" isDisabled={action.pending || (status !== null && !status.terminal)} onPress={() => void start()}>
        {action.pending ? (
          <>
            <Spinner size="sm" label="提交中" />
            提交中…
          </>
        ) : (
          "导出 CSV"
        )}
      </Button>
      {job && status ? (
        <span className="inline-flex flex-wrap items-center gap-2 text-xs text-muted" data-testid="usage-export-status">
          <span>
            导出任务 {job.id}：{status.label}
            {job.row_count !== null ? `（${formatTokens(job.row_count)} 行）` : ""}
          </span>
          {status.done && job.download_url ? (
            <a
              href={job.download_url}
              className="font-medium text-accent underline-offset-4 hover:underline"
              download
              data-testid="usage-export-download"
            >
              下载 CSV
            </a>
          ) : null}
          {status.failed && job.error ? <span className="text-danger">{job.error}</span> : null}
          {status.done ? <span className="text-muted">{usageExportExpiresNote()}</span> : null}
        </span>
      ) : null}
      {action.error ? (
        <ConsoleErrorCard message={action.error.message} requestId={action.error.requestId} />
      ) : null}
    </div>
  );
}
