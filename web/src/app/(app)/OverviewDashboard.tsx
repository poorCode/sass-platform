"use client";

import { useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Card, cn } from "@heroui/react";
import { MultiLineChart } from "@/components/charts";
import { ConsoleErrorCard, StatusChip } from "@/components/console";
import { EmptyState, Kpi, TitledCard } from "@/components/ui";
import { formatPercent, formatTokens, formatTime } from "@/lib/format";
import { formatDuration } from "@/lib/format";
import type { OverviewRange } from "@/lib/consoleModel";
import type { CallRecordListResp, UsageSummaryResp } from "@/lib/consoleTypes";

const RANGE_OPTIONS: { value: OverviewRange; label: string }[] = [
  { value: "24h", label: "近 24 小时" },
  { value: "7d", label: "近 7 天" },
  { value: "30d", label: "近 30 天" },
];

const CHART_COLOR = "var(--chart-2)";

type ChartMetric = "requests" | "tokens";

function shortBucketLabel(bucket: string, range: OverviewRange): string {
  // bucket_start is RFC 3339 UTC; display in Asia/Shanghai (UTC+8, no DST).
  const date = new Date(bucket);
  if (Number.isNaN(date.getTime())) return bucket;
  const shifted = new Date(date.getTime() + 8 * 60 * 60 * 1000);
  const month = String(shifted.getUTCMonth() + 1).padStart(2, "0");
  const day = String(shifted.getUTCDate()).padStart(2, "0");
  if (range === "24h") {
    const hour = String(shifted.getUTCHours()).padStart(2, "0");
    return `${hour}:00`;
  }
  return `${month}-${day}`;
}

/** Computes evenly spaced 0-based y ticks for a chart series maximum. */
function ticksFor(max: number): number[] {
  if (max <= 0) return [0, 1];
  const target = 4;
  const rawStep = max / target;
  const magnitude = 10 ** Math.floor(Math.log10(rawStep));
  const step = Math.max(1, Math.ceil(rawStep / magnitude) * magnitude);
  const ticks: number[] = [];
  for (let v = 0; v < max + step; v += step) {
    ticks.push(v);
    if (ticks.length > 6) break;
  }
  return ticks;
}

/**
 * 概览 dashboard (console-ia §5.1): range Tabs writing `?range=`, 4 KPI cards
 * in a `grid-cols-1 sm:grid-cols-2 lg:grid-cols-4` grid, a usage curve card
 * (`lg:grid-cols-2` with the anomalies card) with a requests/tokens toggle
 * linking to `/usage`, and the latest 5 anomaly calls linking to
 * `/logs?request_id=...`.
 */
export function OverviewDashboard({
  range,
  summary,
  anomalies,
  anomaliesError,
}: {
  range: OverviewRange;
  summary: UsageSummaryResp;
  anomalies: CallRecordListResp["items"];
  anomaliesError: { message: string; requestId: string | null } | null;
}) {
  const router = useRouter();
  const [metric, setMetric] = useState<ChartMetric>("requests");

  const series = useMemo(
    () => summary.series.map((point) => ({ ...point, label: shortBucketLabel(point.bucket_start, range) })),
    [summary.series, range],
  );

  const chartData = useMemo(
    () =>
      series.map((point) => ({
        label: point.label,
        value: metric === "requests" ? point.requests : point.total_tokens,
      })),
    [series, metric],
  );
  const maxValue = chartData.reduce((acc, row) => Math.max(acc, row.value), 0);
  const yTicks = ticksFor(maxValue);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div
          role="tablist"
          aria-label="时间范围"
          className="inline-flex rounded-xl bg-surface p-1"
        >
          {RANGE_OPTIONS.map((option) => {
            const active = option.value === range;
            return (
              <button
                key={option.value}
                type="button"
                role="tab"
                aria-selected={active}
                data-active={active ? "true" : undefined}
                onClick={() => router.push(option.value === "24h" ? "/" : `/?range=${option.value}`)}
                className={cn(
                  "h-8 rounded-lg px-3 text-sm font-medium outline-none focus-visible:ring-2 focus-visible:ring-focus",
                  active ? "bg-default text-foreground" : "text-muted hover:text-foreground",
                )}
              >
                {option.label}
              </button>
            );
          })}
        </div>
        <p className="text-xs text-muted">数据范围：当前组织 · 全部项目</p>
      </div>

      <div
        data-testid="overview-kpi-grid"
        className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4"
      >
        <Kpi title="请求数" value={formatTokens(summary.requests)} />
        <Kpi title="Token 总量" value={formatTokens(summary.total_tokens)} />
        <Kpi title="错误率" value={formatPercent(summary.error_rate)} />
        <Kpi title="平均延迟" value={formatDuration(summary.avg_latency_ms)} />
      </div>

      <div data-testid="overview-chart-grid" className="grid grid-cols-1 gap-3 lg:grid-cols-2">
        <TitledCard
          title="用量曲线"
          headerAction={
            <div className="inline-flex rounded-lg bg-default p-0.5" role="group" aria-label="曲线指标">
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
                  className={cn(
                    "h-7 rounded-md px-2.5 text-xs font-medium outline-none focus-visible:ring-2 focus-visible:ring-focus",
                    metric === option.value ? "bg-surface text-foreground" : "text-muted",
                  )}
                >
                  {option.label}
                </button>
              ))}
            </div>
          }
        >
          <Card.Content className="flex flex-col gap-2">
            {chartData.length === 0 ? (
              <EmptyState
                title="暂无用量数据"
                description="所选时间范围内没有调用；完成调用后这里会出现请求数 / token 曲线。"
              />
            ) : (
              <>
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
                  xTicks={chartData.length > 8 ? chartData.filter((_, i) => i % Math.ceil(chartData.length / 6) === 0 || i === chartData.length - 1).map((r) => r.label) : undefined}
                  yTickFormatter={(v) => formatTokens(v)}
                  height={220}
                  ariaLabel="用量曲线"
                />
                <Link
                  href="/usage"
                  className="self-end text-xs font-medium text-accent underline-offset-4 hover:underline"
                >
                  查看用量明细 →
                </Link>
              </>
            )}
          </Card.Content>
        </TitledCard>

        <TitledCard title="最近异常调用">
          <Card.Content className="flex flex-col gap-2">
            {anomaliesError ? (
              <ConsoleErrorCard message={anomaliesError.message} requestId={anomaliesError.requestId} />
            ) : anomalies.length === 0 ? (
              <EmptyState
                title="最近 24 小时没有异常调用"
                description="出现 4xx / 5xx 调用时会在这里列出最近 5 条，点击可查看详情。"
              />
            ) : (
              <ul className="flex flex-col" data-testid="overview-anomalies">
                {anomalies.map((record) => (
                  <li key={record.request_id} className="border-b border-separator last:border-b-0">
                    <Link
                      href={`/logs?request_id=${encodeURIComponent(record.request_id)}`}
                      className="flex flex-wrap items-center justify-between gap-2 rounded-lg px-1 py-2 text-sm outline-none hover:bg-default focus-visible:ring-2 focus-visible:ring-focus"
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        <StatusChip
                          label={String(record.http_status)}
                          tone={record.http_status >= 500 ? "danger" : "warning"}
                        />
                        <code className="truncate font-mono text-xs text-foreground">
                          {record.error_code ?? "—"}
                        </code>
                      </span>
                      <span className="text-xs text-muted">
                        {record.model ?? "—"} · {formatDuration(record.latency_ms)} ·{" "}
                        {formatTime(record.recorded_at)}
                      </span>
                    </Link>
                  </li>
                ))}
              </ul>
            )}
          </Card.Content>
        </TitledCard>
      </div>
    </div>
  );
}
