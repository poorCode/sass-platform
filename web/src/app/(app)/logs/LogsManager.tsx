"use client";

import { useRouter } from "next/navigation";
import { Button, Card, Sheet, Table } from "@heroui/react";
import { ConsoleErrorCard, StatusChip } from "@/components/console";
import {
  ClearFiltersButton,
  CopyButton,
  EmptyState,
  FilterCapsule,
  SearchCapsule,
  TimeRangeCapsule,
  TitledCard,
} from "@/components/ui";
import { formatTime, formatDuration, formatTokens } from "@/lib/format";
import { buildQueryString } from "@/lib/query";
import {
  LOGS_RANGES,
  buildLogsClearQuery,
  buildTroubleshootingText,
  usageNoteLabel,
  validateDateRange,
  type LogsRange,
} from "@/lib/consoleModel";
import { callRecordErrorView } from "@/lib/errorCatalog";
import type { CallRecordDetailResp, CallRecordItem } from "@/lib/consoleTypes";

type Option = { id: string; name: string };

export type DetailState =
  | { kind: "found"; data: CallRecordDetailResp }
  | { kind: "not_found" }
  | { kind: "error"; message: string; requestId: string | null };

const STATUS_FILTERS = [
  { value: "2xx", label: "2xx 成功" },
  { value: "4xx", label: "4xx 客户端错误" },
  { value: "5xx", label: "5xx 服务端错误" },
];

const SORT_FILTERS = [
  { value: "-latency_ms", label: "耗时最长" },
];

function statusTone(status: number): "success" | "warning" | "danger" {
  if (status >= 500) return "danger";
  if (status >= 400) return "warning";
  return "success";
}

/**
 * 调用记录 client surface (console-ia §5.4): filter row (error_code /
 * request_id search capsules, Key / 模型 / 状态 / 排序 / 时间范围 filter
 * capsules) writing `?key=&model=&status=&error_code=&request_id_filter=
 * &range=&from=&to=&sort=`, cursor-paginated table (row click →
 * `?request_id=` deep link) and the detail Sheet (desktop right side sheet,
 * mobile full-screen) with error-code explanation, latency/TTFT, token
 * snapshot, metered/usage_note, upstream error summary, UsageEvent locator
 * and copy troubleshooting info.
 */
export function LogsManager({
  project,
  keys,
  models,
  keyFilter,
  modelFilter,
  status,
  errorCode,
  requestIdFilter,
  range,
  from,
  to,
  sort,
  cursor,
  records,
  nextCursor,
  listError,
  detailRequestId,
  detail,
}: {
  project: { id: string; name: string } | null;
  keys: Option[];
  models: Option[];
  keyFilter: string;
  modelFilter: string;
  status: string;
  errorCode: string;
  requestIdFilter: string;
  range: LogsRange;
  from: string;
  to: string;
  sort: string;
  cursor: string;
  records: CallRecordItem[];
  nextCursor: string | null;
  listError: { message: string; requestId: string | null } | null;
  detailRequestId: string;
  detail: DetailState | null;
}) {
  const router = useRouter();

  // URL query params: the list filter is `request_id_filter` (so `request_id`
  // is reserved for the detail drawer deep link). The API receives `request_id`.
  // `range` carries the preset (24h/7d/30d) or `custom` with UTC from/to; a
  // preset is expressed by `range` alone (the page computes from/to per
  // request), so `from`/`to` are written only for a custom range.
  const buildUrlQuery = (updates: {
    key?: string;
    model?: string;
    status?: string;
    error_code?: string;
    request_id_filter?: string;
    range?: string;
    from?: string;
    to?: string;
    sort?: string;
    cursor?: string;
    request_id?: string;
  }) => {
    const nextRange = updates.range ?? range;
    const isCustom = nextRange === "custom";
    return buildQueryString({
      project: project?.id,
      key: updates.key ?? keyFilter,
      model: updates.model ?? modelFilter,
      status: updates.status ?? status,
      error_code: updates.error_code ?? errorCode,
      request_id_filter: updates.request_id_filter ?? requestIdFilter,
      range: nextRange,
      from: isCustom ? (updates.from ?? from) : "",
      to: isCustom ? (updates.to ?? to) : "",
      sort: updates.sort ?? sort,
      cursor: updates.cursor ?? "",
      request_id: updates.request_id ?? "",
    });
  };

  const navigate = (updates: Parameters<typeof buildUrlQuery>[0], opts: { replace?: boolean } = {}) => {
    const query = buildUrlQuery(updates);
    const href = query ? `/logs?${query}` : "/logs";
    if (opts.replace) {
      router.replace(href);
    } else {
      router.push(href);
    }
  };

  const applyPreset = (next: string) => {
    // Presets write only `range`; the server computes from/to per request.
    navigate({ range: next, cursor: "" });
  };

  const applyCustom = (next: { from: string; to: string }): string | null => {
    const failure = validateDateRange(next.from, next.to);
    if (failure) return failure;
    navigate({ range: "custom", from: next.from, to: next.to, cursor: "" });
    return null;
  };

  const clearFilters = () => {
    const query = buildLogsClearQuery(project?.id);
    router.push(query ? `/logs?${query}` : "/logs");
  };

  const openDetail = (requestId: string) => {
    navigate({ request_id: requestId });
  };

  const closeDetail = () => {
    // Drop ?request_id= while keeping the list filters/cursor.
    navigate({ request_id: "" });
  };

  // The default 24h preset without filters is not a "filter"; range custom or
  // a non-default preset is.
  const otherFilters = Boolean(keyFilter || modelFilter || status || errorCode || requestIdFilter || sort);
  const rangeFilter = range !== "24h";
  const hasFilters = otherFilters || rangeFilter;
  const detailOpen = detailRequestId !== "" && detail !== null;

  return (
    <div className="flex flex-col gap-4">
      {project ? (
        <p className="text-sm text-muted" data-testid="project-hint">
          当前项目：<span className="font-medium text-foreground">{project.name}</span>
          {" · "}默认展示最近 24 小时（UTC）的调用记录，行点击查看详情。
        </p>
      ) : null}

      <div
        role="search"
        aria-label="按条件筛选调用记录"
        className="flex flex-wrap items-center gap-2"
      >
        <SearchCapsule
          label="error_code"
          placeholder="如 rate_limit_exceeded"
          value={errorCode}
          onCommit={(next) => navigate({ error_code: next, cursor: "" }, { replace: true })}
          inputClassName="w-[200px] max-w-full"
        />
        <SearchCapsule
          label="request_id"
          placeholder="req_..."
          value={requestIdFilter}
          mode="enter"
          onCommit={(next) => navigate({ request_id_filter: next, cursor: "" }, { replace: true })}
          inputClassName="w-[220px] max-w-full"
          clearLabel="清除 request_id"
        />
        <FilterCapsule
          name="API Key"
          ariaLabel="Key 筛选"
          value={keyFilter}
          allLabel="全部 Key"
          options={keys.map((k) => ({ value: k.id, label: k.name }))}
          onChange={(next) => navigate({ key: next, cursor: "" })}
        />
        <FilterCapsule
          name="模型"
          ariaLabel="模型筛选"
          value={modelFilter}
          allLabel="全部模型"
          options={models.map((m) => ({ value: m.id, label: m.name }))}
          onChange={(next) => navigate({ model: next, cursor: "" })}
        />
        <FilterCapsule
          name="状态"
          ariaLabel="状态码类"
          value={status}
          allLabel="全部状态"
          options={STATUS_FILTERS}
          onChange={(next) => navigate({ status: next, cursor: "" })}
        />
        <FilterCapsule
          name="排序"
          ariaLabel="排序"
          value={sort === "-latency_ms" ? "-latency_ms" : ""}
          allLabel="最新优先"
          options={SORT_FILTERS}
          onChange={(next) => navigate({ sort: next, cursor: "" })}
        />
        <TimeRangeCapsule
          ariaLabel="时间范围"
          presets={LOGS_RANGES}
          range={range}
          from={from}
          to={to}
          onPreset={applyPreset}
          onCustom={applyCustom}
        />
        {hasFilters ? <ClearFiltersButton onClear={clearFilters} /> : null}
      </div>

      {listError ? <ConsoleErrorCard message={listError.message} requestId={listError.requestId} /> : null}

      <TitledCard title={`调用记录${records.length > 0 ? `（${records.length}）` : ""}`}>
        {records.length === 0 && !listError ? (
          <Card.Content>
            {hasFilters ? (
              <EmptyState
                title="没有符合条件的调用记录"
                description="请调整筛选条件或时间范围；默认只查询最近 24 小时。"
                action={
                  <Button size="sm" variant="secondary" onPress={clearFilters}>
                    清除筛选
                  </Button>
                }
              />
            ) : (
              <EmptyState
                title="最近 24 小时没有调用记录"
                description="完成一次 API 调用后，调用记录会出现在这里。"
              />
            )}
          </Card.Content>
        ) : records.length > 0 ? (
          <Card.Content className="px-0 pb-0">
            <Table role="group" aria-label="调用记录 table">
              <Table.ScrollContainer role="group" aria-label="调用记录 table scroller">
                <Table.Content aria-label="调用记录" className="min-w-[1120px]">
                  <Table.Header>
                    <Table.Column isRowHeader>时间</Table.Column>
                    <Table.Column>request id</Table.Column>
                    <Table.Column>模型</Table.Column>
                    <Table.Column>状态</Table.Column>
                    <Table.Column>错误码</Table.Column>
                    <Table.Column>耗时</Table.Column>
                    <Table.Column>TTFT</Table.Column>
                    <Table.Column>tokens</Table.Column>
                    <Table.Column>计量</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {records.map((record) => (
                      <Table.Row
                        key={record.request_id}
                        id={record.request_id}
                        className="cursor-pointer"
                      >
                        <Table.Cell className="text-sm text-muted">
                          <button
                            type="button"
                            className="text-left outline-none focus-visible:ring-2 focus-visible:ring-focus"
                            onClick={() => openDetail(record.request_id)}
                          >
                            {formatTime(record.recorded_at)}
                          </button>
                        </Table.Cell>
                        <Table.Cell>
                          <span className="inline-flex items-center gap-1">
                            <button
                              type="button"
                              onClick={() => openDetail(record.request_id)}
                              className="font-mono text-xs text-accent underline-offset-4 hover:underline"
                            >
                              {record.request_id}
                            </button>
                            <CopyButton value={record.request_id} copyLabel="复制 request_id" variant="ghost" size="sm" />
                          </span>
                        </Table.Cell>
                        <Table.Cell className="text-sm">{record.model ?? "—"}</Table.Cell>
                        <Table.Cell>
                          <button type="button" onClick={() => openDetail(record.request_id)}>
                            <StatusChip label={String(record.http_status)} tone={statusTone(record.http_status)} />
                          </button>
                        </Table.Cell>
                        <Table.Cell className="font-mono text-xs">{record.error_code ?? "—"}</Table.Cell>
                        <Table.Cell className="text-sm">{formatDuration(record.latency_ms)}</Table.Cell>
                        <Table.Cell className="text-sm">{record.ttft_ms !== null ? formatDuration(record.ttft_ms) : "—"}</Table.Cell>
                        <Table.Cell className="text-sm tabular-nums">
                          {record.token_snapshot && typeof record.token_snapshot.total_tokens === "number"
                            ? formatTokens(record.token_snapshot.total_tokens)
                            : "—"}
                        </Table.Cell>
                        <Table.Cell className="text-sm">{record.metered ? "已计量" : "未计量"}</Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          </Card.Content>
        ) : null}

        {nextCursor || cursor ? (
          <Card.Content className="flex justify-end gap-2">
            {cursor ? (
              <Button size="sm" variant="ghost" onPress={() => navigate({ cursor: "" })}>
                返回第一页
              </Button>
            ) : null}
            {nextCursor ? (
              <Button size="sm" variant="secondary" onPress={() => navigate({ cursor: nextCursor })}>
                下一页
              </Button>
            ) : null}
          </Card.Content>
        ) : null}
      </TitledCard>

      <LogDetailSheet
        requestId={detailRequestId}
        detail={detail}
        isOpen={detailOpen}
        onClose={closeDetail}
      />
    </div>
  );
}


// ---------------------------------------------------------------------------
// Detail Sheet (desktop right side sheet, mobile full-screen)
// ---------------------------------------------------------------------------

function LogDetailSheet({
  requestId,
  detail,
  isOpen,
  onClose,
}: {
  requestId: string;
  detail: DetailState | null;
  isOpen: boolean;
  onClose: () => void;
}) {
  return (
    <Sheet isOpen={isOpen} onOpenChange={(open) => {
      if (!open) onClose();
    }} placement="right">
      <Sheet.Backdrop variant="blur">
        <Sheet.Content className="w-full max-w-none rounded-none md:w-[520px] md:rounded-l-2xl">
          <Sheet.Dialog
            aria-label="调用详情"
            data-testid="log-detail-sheet"
            className="h-full w-full rounded-none p-0 shadow-none"
          >
            <Sheet.Header className="flex items-center justify-between gap-2 border-b border-separator px-4 py-3">
              <Sheet.Heading className="text-base font-semibold text-foreground">
                调用详情
              </Sheet.Heading>
              <Sheet.CloseTrigger aria-label="关闭详情" />
            </Sheet.Header>
            <Sheet.Body className="flex flex-col gap-4 overflow-y-auto px-4 py-4">
              {detail === null || detail.kind === "not_found" ? (
                <EmptyState
                  title="未找到该调用记录"
                  description={`当前组织中不存在 request_id 为 ${requestId || "—"} 的调用记录，请确认 request_id 是否正确或已超过保留期。`}
                />
              ) : detail.kind === "error" ? (
                <ConsoleErrorCard message={detail.message} requestId={detail.requestId} />
              ) : (
                <LogDetailBody detail={detail.data} />
              )}
            </Sheet.Body>
          </Sheet.Dialog>
        </Sheet.Content>
      </Sheet.Backdrop>
    </Sheet>
  );
}

const SNAPSHOT_KEYS = [
  { key: "input_tokens", label: "输入 tokens" },
  { key: "output_tokens", label: "输出 tokens" },
  { key: "cache_read_tokens", label: "缓存读取 tokens" },
  { key: "total_tokens", label: "总 tokens" },
] as const;

function numberOrNull(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? value : null;
}

function stringOrNull(value: unknown): string | null {
  return typeof value === "string" && value !== "" ? value : null;
}

function LogDetailBody({ detail }: { detail: CallRecordDetailResp }) {
  const { record, usage_event_found, usage_event } = detail;
  const errorView = callRecordErrorView({
    request_id: record.request_id,
    recorded_at: record.recorded_at,
    model: record.model,
    error_code: record.error_code,
    error_message: record.error_message,
    upstream_error: record.upstream_error,
  });
  const troubleshooting = buildTroubleshootingText({
    request_id: record.request_id,
    recorded_at: record.recorded_at,
    model: record.model,
    error_code: record.error_code,
  });
  const snapshot = record.token_snapshot ?? {};
  const upstream = record.upstream_error ?? null;
  const upstreamEntries = upstream
    ? (Object.entries(upstream).filter(([, value]) => value !== null && value !== "") as [string, unknown][])
    : [];

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <StatusChip label={String(record.http_status)} tone={statusTone(record.http_status)} />
        {record.metered ? (
          <StatusChip label="已计量" tone="accent" />
        ) : (
          <StatusChip label="未计量" tone="default" />
        )}
        {record.stream ? <StatusChip label="流式" tone="default" /> : null}
        <span className="text-xs text-muted">{formatTime(record.recorded_at)}</span>
        <span className="ml-auto">
          <CopyButton
            value={troubleshooting}
            label="复制排查信息"
            copyLabel="复制排查信息"
            copiedLabel="已复制"
            variant="secondary"
            size="sm"
          />
        </span>
      </div>

      <dl className="grid grid-cols-[96px_1fr] gap-x-3 gap-y-2 rounded-xl bg-default px-3 py-2.5 text-sm">
        <dt className="text-muted">request_id</dt>
        <dd className="flex min-w-0 items-center gap-1">
          <code className="min-w-0 select-all break-all font-mono text-xs text-foreground">
            {record.request_id}
          </code>
          <CopyButton value={record.request_id} copyLabel="复制 request_id" variant="ghost" size="sm" />
        </dd>
        <dt className="text-muted">端点</dt>
        <dd className="font-mono text-xs text-foreground">
          {record.endpoint}
          {record.stream ? "（stream: true）" : ""}
        </dd>
        <dt className="text-muted">模型</dt>
        <dd className="text-foreground">{record.model ?? "—"}</dd>
        <dt className="text-muted">耗时</dt>
        <dd className="text-foreground">{formatDuration(record.latency_ms)}</dd>
        <dt className="text-muted">TTFT</dt>
        <dd className="text-foreground">
          {record.ttft_ms !== null ? formatDuration(record.ttft_ms) : "—（非流式或未记录）"}
        </dd>
      </dl>

      <section className="flex flex-col gap-2" aria-label="错误信息">
        <h3 className="text-sm font-semibold text-foreground">状态与错误</h3>
        {record.error_code || record.error_message ? (
          <div className="flex flex-col gap-2 rounded-xl border border-separator px-3 py-2.5 text-sm">
            <div className="flex flex-wrap items-center gap-2">
              <code className="font-mono text-xs text-foreground">{record.error_code ?? "—"}</code>
              {errorView.retryable !== null ? (
                <StatusChip
                  label={errorView.retryable ? "可重试" : "不可重试"}
                  tone={errorView.retryable ? "success" : "danger"}
                />
              ) : null}
            </div>
            {errorView.description ? (
              <p className="text-foreground">{errorView.description}</p>
            ) : null}
            {errorView.action ? (
              <p className="text-muted">
                建议动作：<span className="text-foreground">{errorView.action}</span>
              </p>
            ) : null}
            {record.error_message ? (
              <p className="break-words text-xs text-muted">原始信息：{record.error_message}</p>
            ) : null}
          </div>
        ) : (
          <p className="text-sm text-muted">本次调用成功，无错误码。</p>
        )}
      </section>

      <section className="flex flex-col gap-2" aria-label="token 快照">
        <h3 className="text-sm font-semibold text-foreground">Token 快照</h3>
        {record.token_snapshot && Object.keys(snapshot).length > 0 ? (
          <dl className="grid grid-cols-2 gap-2 sm:grid-cols-4">
            {SNAPSHOT_KEYS.map((item) => (
              <div key={item.key} className="rounded-xl border border-separator px-3 py-2">
                <dt className="text-xs text-muted">{item.label}</dt>
                <dd className="text-base font-semibold tabular-nums text-foreground">
                  {numberOrNull(snapshot[item.key]) !== null
                    ? formatTokens(numberOrNull(snapshot[item.key]) as number)
                    : "—"}
                </dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className="text-sm text-muted">无 token 快照（未计量或未记录）。</p>
        )}
        {typeof snapshot.estimated === "boolean" ? (
          <p className="text-xs text-muted">
            {snapshot.estimated ? "该快照为估算值（estimated: true）。" : "该快照来自上游返回（非估算）。"}
          </p>
        ) : null}
      </section>

      <section className="flex flex-col gap-2" aria-label="计量信息">
        <h3 className="text-sm font-semibold text-foreground">计量</h3>
        <dl className="grid grid-cols-[96px_1fr] gap-x-3 gap-y-2 rounded-xl bg-default px-3 py-2.5 text-sm">
          <dt className="text-muted">是否计量</dt>
          <dd className="text-foreground">{record.metered ? "是（metered: true）" : "否（metered: false）"}</dd>
          <dt className="text-muted">usage_note</dt>
          <dd className="text-foreground">
            {record.usage_note ? (
              <>
                <code className="font-mono text-xs">{record.usage_note}</code>
                <span className="ml-2 text-muted">{usageNoteLabel(record.usage_note)}</span>
              </>
            ) : (
              "—"
            )}
          </dd>
          <dt className="text-muted">UsageEvent</dt>
          <dd className="text-foreground" data-testid="usage-event-locator">
            {usage_event_found && usage_event.found ? (
              <>
                已找到对应 UsageEvent（request_id 一致，状态：
                <code className="font-mono text-xs">{usage_event.status}</code>），可在用量导出中按
                request_id 对齐该条记录。
              </>
            ) : (
              "未找到对应 UsageEvent（未计量的调用不产生 UsageEvent）。"
            )}
          </dd>
        </dl>
      </section>

      <section className="flex flex-col gap-2" aria-label="上游错误摘要">
        <h3 className="text-sm font-semibold text-foreground">上游错误摘要</h3>
        {upstream && upstreamEntries.length > 0 ? (
          <dl className="grid grid-cols-[80px_1fr] gap-x-3 gap-y-1.5 rounded-xl border border-separator px-3 py-2.5 text-sm">
            {upstreamEntries.map(([key, value]) => (
              <div key={key} className="contents">
                <dt className="font-mono text-xs text-muted">{key}</dt>
                <dd className="break-words text-foreground">
                  {stringOrNull(value) ?? JSON.stringify(value)}
                </dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className="text-sm text-muted">无上游错误摘要。</p>
        )}
      </section>
    </div>
  );
}
