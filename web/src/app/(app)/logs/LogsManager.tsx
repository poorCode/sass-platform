"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card, Input, Label, ListBox, Select, Sheet, Table } from "@heroui/react";
import { ConsoleErrorCard, StatusChip } from "@/components/console";
import {
  CopyButton,
  EmptyState,
  FormField,
  TitledCard,
  showErrorToast,
} from "@/components/ui";
import { formatTime, formatDuration, formatTokens } from "@/lib/format";
import { buildQueryString } from "@/lib/query";
import {
  buildTroubleshootingText,
  usageNoteLabel,
} from "@/lib/consoleModel";
import { callRecordErrorView } from "@/lib/errorCatalog";
import type { CallRecordDetailResp, CallRecordItem } from "@/lib/consoleTypes";

type Option = { id: string; name: string };

export type DetailState =
  | { kind: "found"; data: CallRecordDetailResp }
  | { kind: "not_found" }
  | { kind: "error"; message: string; requestId: string | null };

const STATUS_FILTERS = [
  { value: "", label: "全部" },
  { value: "2xx", label: "2xx 成功" },
  { value: "4xx", label: "4xx 客户端错误" },
  { value: "5xx", label: "5xx 服务端错误" },
];

function isoToLocalInput(iso: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

function localInputToIso(value: string): string {
  if (!value.trim()) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  return date.toISOString().replace(/\.\d{3}Z$/, "Z");
}

function statusTone(status: number): "success" | "warning" | "danger" {
  if (status >= 500) return "danger";
  if (status >= 400) return "warning";
  return "success";
}

/**
 * 调用记录 client surface (console-ia §5.4): filter bar writing `?key=&model=
 * &status=&error_code=&request_id_filter=&from=&to=`, cursor-paginated table
 * (row click → `?request_id=` deep link) and the detail Sheet (desktop right
 * side sheet, mobile full-screen) with error-code explanation, latency/TTFT,
 * token snapshot, metered/usage_note, upstream error summary, UsageEvent
 * locator and copy troubleshooting info.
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
  const [errorCodeInput, setErrorCodeInput] = useState(errorCode);
  const [fromInput, setFromInput] = useState(from ? isoToLocalInput(from) : "");
  const [toInput, setToInput] = useState(to ? isoToLocalInput(to) : "");

  // URL query params: the list filter is `request_id_filter` (so `request_id`
  // is reserved for the detail drawer deep link). The API receives `request_id`.
  const buildUrlQuery = (updates: {
    key?: string;
    model?: string;
    status?: string;
    error_code?: string;
    request_id_filter?: string;
    from?: string;
    to?: string;
    sort?: string;
    cursor?: string;
    request_id?: string;
  }) =>
    buildQueryString({
      project: project?.id,
      key: updates.key ?? keyFilter,
      model: updates.model ?? modelFilter,
      status: updates.status ?? status,
      error_code: updates.error_code ?? errorCode,
      request_id_filter: updates.request_id_filter ?? requestIdFilter,
      from: updates.from ?? from,
      to: updates.to ?? to,
      sort: updates.sort ?? sort,
      cursor: updates.cursor ?? "",
      request_id: updates.request_id ?? "",
    });

  const navigate = (updates: Parameters<typeof buildUrlQuery>[0]) => {
    const query = buildUrlQuery(updates);
    router.push(query ? `/logs?${query}` : "/logs");
  };

  const clearFilters = () => {
    setErrorCodeInput("");
    setFromInput("");
    setToInput("");
    router.push(project ? `/logs?project=${encodeURIComponent(project.id)}` : "/logs");
  };

  const openDetail = (requestId: string) => {
    navigate({ request_id: requestId });
  };

  const closeDetail = () => {
    // Drop ?request_id= while keeping the list filters/cursor.
    navigate({ request_id: "" });
  };

  const hasFilters = Boolean(keyFilter || modelFilter || status || errorCode || requestIdFilter || from || to);
  const detailOpen = detailRequestId !== "" && detail !== null;

  return (
    <div className="flex flex-col gap-4">
      {project ? (
        <p className="text-sm text-muted" data-testid="project-hint">
          当前项目：<span className="font-medium text-foreground">{project.name}</span>
          {" · "}默认展示最近 24 小时（UTC）的调用记录，行点击查看详情。
        </p>
      ) : null}

      <TitledCard title="筛选">
        <Card.Content className="flex flex-col gap-3">
          <div className="flex flex-wrap items-end gap-3">
            <Select
              className="w-[170px]"
              aria-label="Key 筛选"
              selectedKey={keyFilter || "all"}
              onSelectionChange={(key) => {
                if (key === null) return;
                navigate({ key: String(key) === "all" ? "" : String(key), cursor: "" });
              }}
            >
              <Label className="text-xs font-medium text-muted">API Key</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox aria-label="Key 选项">
                  <ListBox.Item id="all" textValue="全部 Key">
                    全部 Key
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                  {keys.map((k) => (
                    <ListBox.Item key={k.id} id={k.id} textValue={k.name}>
                      {k.name}
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>

            <Select
              className="w-[150px]"
              aria-label="模型筛选"
              selectedKey={modelFilter || "all"}
              onSelectionChange={(key) => {
                if (key === null) return;
                navigate({ model: String(key) === "all" ? "" : String(key), cursor: "" });
              }}
            >
              <Label className="text-xs font-medium text-muted">模型</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox aria-label="模型选项">
                  <ListBox.Item id="all" textValue="全部模型">
                    全部模型
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                  {models.map((m) => (
                    <ListBox.Item key={m.id} id={m.id} textValue={m.name}>
                      {m.name}
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>

            <Select
              className="w-[150px]"
              aria-label="状态码类"
              selectedKey={status || "all"}
              onSelectionChange={(key) => {
                if (key === null) return;
                navigate({ status: String(key) === "all" ? "" : String(key), cursor: "" });
              }}
            >
              <Label className="text-xs font-medium text-muted">状态</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox aria-label="状态选项">
                  {STATUS_FILTERS.map((option) => (
                    <ListBox.Item
                      key={option.value || "all"}
                      id={option.value || "all"}
                      textValue={option.label}
                    >
                      {option.label}
                      <ListBox.ItemIndicator />
                    </ListBox.Item>
                  ))}
                </ListBox>
              </Select.Popover>
            </Select>

            <Select
              className="w-[130px]"
              aria-label="排序"
              selectedKey={sort || "newest"}
              onSelectionChange={(key) => {
                if (key === null) return;
                const next = String(key) === "newest" ? "" : String(key);
                navigate({ sort: next, cursor: "" });
              }}
            >
              <Label className="text-xs font-medium text-muted">排序</Label>
              <Select.Trigger>
                <Select.Value />
                <Select.Indicator />
              </Select.Trigger>
              <Select.Popover>
                <ListBox aria-label="排序选项">
                  <ListBox.Item id="newest" textValue="最新优先">
                    最新优先
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                  <ListBox.Item id="-latency_ms" textValue="耗时最长">
                    耗时最长
                    <ListBox.ItemIndicator />
                  </ListBox.Item>
                </ListBox>
              </Select.Popover>
            </Select>
          </div>

          <div className="flex flex-wrap items-end gap-3">
            <form
              role="search"
              aria-label="按条件筛选调用记录"
              className="flex flex-wrap items-end gap-2"
              onSubmit={(event) => {
                event.preventDefault();
                const fromIso = localInputToIso(fromInput);
                const toIso = localInputToIso(toInput);
                if (fromIso && toIso && new Date(fromIso) >= new Date(toIso)) {
                  showErrorToast("开始时间必须早于结束时间");
                  return;
                }
                navigate({ error_code: errorCodeInput.trim(), from: fromIso, to: toIso, cursor: "" });
              }}
            >
              <FormField
                label="error_code"
                name="error_code"
                type="search"
                placeholder="如 rate_limit_exceeded"
                value={errorCodeInput}
                onValueChange={setErrorCodeInput}
                className="w-[200px]"
              />
              <div className="flex flex-col gap-1.5">
                <label htmlFor="logs-from" className="text-xs font-medium text-muted">
                  开始时间
                </label>
                <Input
                  id="logs-from"
                  type="datetime-local"
                  value={fromInput}
                  onChange={(event) => setFromInput(event.target.value)}
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="logs-to" className="text-xs font-medium text-muted">
                  结束时间
                </label>
                <Input
                  id="logs-to"
                  type="datetime-local"
                  value={toInput}
                  onChange={(event) => setToInput(event.target.value)}
                />
              </div>
              <Button type="submit" size="sm">
                应用筛选
              </Button>
            </form>
            <RequestIdJump
              initialValue={requestIdFilter}
              onJump={(value) => navigate({ request_id_filter: value.trim(), cursor: "" })}
            />
            {hasFilters ? (
              <Button size="sm" variant="ghost" onPress={clearFilters}>
                清除筛选
              </Button>
            ) : null}
          </div>
        </Card.Content>
      </TitledCard>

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

function RequestIdJump({
  initialValue,
  onJump,
}: {
  initialValue: string;
  onJump: (value: string) => void;
}) {
  const [value, setValue] = useState(initialValue);
  return (
    <form
      role="search"
      aria-label="按 request_id 搜索"
      className="flex items-end gap-2"
      onSubmit={(event) => {
        event.preventDefault();
        onJump(value);
      }}
    >
      <FormField
        label="request_id"
        name="request_id_filter"
        type="search"
        placeholder="req_..."
        value={value}
        onValueChange={setValue}
        className="w-[220px]"
      />
      <Button type="submit" size="sm" variant="secondary">
        搜索
      </Button>
    </form>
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
