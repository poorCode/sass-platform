import type { Metadata } from "next";
import Link from "next/link";
import { Card, Table } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { OpsNavButton, OpsStatusChip } from "@/components/ops";
import {
  MODEL_STATUSES,
  modelStatusLabel,
  modelStatusTone,
  priceSummary,
  type OpsModelItem,
  type OpsModelListResponse,
} from "@/lib/opsModel";
import { opsPageFetch } from "@/lib/opsSession";
import { buildQueryString } from "@/lib/query";
import { formatTime } from "@/lib/format";
import { ModelsFilterForm } from "./ModelsFilterForm";

export const metadata: Metadata = {
  title: "模型目录",
};

// Request-time page: ops session cookie and URL query are read on every
// request, so navigation blocks. A layout's `instant = false` does not cover
// child pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

type ModelsPageProps = {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
};

function first(value: string | string[] | undefined): string {
  if (Array.isArray(value)) return value[0] ?? "";
  return value ?? "";
}

const PAGE_LIMIT = 20;

/**
 * `/ops/models` (ops-console §5): model catalog table across all statuses with
 * status filter, search, cursor pagination and a "新建模型" action. Filters and
 * pagination are driven by the URL query and fetched on the server.
 */
export default async function OpsModelsPage({ searchParams }: ModelsPageProps) {
  const params = await searchParams;
  const status = first(params.status);
  const q = first(params.q);
  const cursor = first(params.cursor);

  const validStatus = MODEL_STATUSES.includes(status as (typeof MODEL_STATUSES)[number])
    ? status
    : "";
  const query = buildQueryString({ status: validStatus, q: q.trim(), limit: PAGE_LIMIT, cursor });
  const data = await opsPageFetch<OpsModelListResponse>(`/models?${query}`);
  const nextQuery = buildQueryString({
    status: validStatus,
    q: q.trim(),
    cursor: data.next_cursor ?? "",
  });
  const nextHref = data.next_cursor ? `/ops/models?${nextQuery}` : null;
  const filterQuery = buildQueryString({ status: validStatus, q: q.trim() });

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
            模型目录
          </h1>
          <p className="mt-1 text-sm text-muted">全部状态的模型、当前生效价格与生命周期管理。</p>
        </div>
        <OpsNavButton href="/ops/models/new" variant="primary">
          新建模型
        </OpsNavButton>
      </div>

      <ModelsFilterForm key={`${status}:${q}`} status={status} q={q} />

      <TitledCard title={`模型列表${data.items.length > 0 ? `（${data.items.length}）` : ""}`}>
        {data.items.length === 0 ? (
          <Card.Content>
            <EmptyState
              title="没有找到模型"
              description={
                q.trim() || status
                  ? "没有符合当前筛选条件的模型，请调整状态筛选或搜索关键词。"
                  : "模型目录为空，点击「新建模型」添加第一个模型。"
              }
              action={<OpsNavButton href="/ops/models/new" size="sm">新建模型</OpsNavButton>}
            />
          </Card.Content>
        ) : (
          <Card.Content className="px-0 pb-0">
            <Table>
              <Table.ScrollContainer>
                <Table.Content aria-label="模型列表" className="min-w-[1040px]">
                  <Table.Header>
                    <Table.Column isRowHeader>模型名称</Table.Column>
                    <Table.Column>提供方</Table.Column>
                    <Table.Column>状态</Table.Column>
                    <Table.Column>上下文窗口</Table.Column>
                    <Table.Column>输出上限</Table.Column>
                    <Table.Column>当前生效价格</Table.Column>
                    <Table.Column>更新时间</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {data.items.map((model) => (
                      <ModelRow key={model.id} model={model} />
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          </Card.Content>
        )}
      </TitledCard>

      {nextHref ? (
        <div className="flex justify-end">
          <Link
            href={nextHref}
            className="inline-flex h-9 items-center rounded-xl border border-separator bg-surface px-3 text-sm font-medium text-foreground outline-none hover:bg-default focus-visible:ring-2 focus-visible:ring-focus"
          >
            下一页
          </Link>
        </div>
      ) : null}
      {cursor ? (
        <div className="flex justify-start">
          <Link
            href={`/ops/models${filterQuery ? `?${filterQuery}` : ""}`}
            className="text-sm font-medium text-accent underline-offset-4 hover:underline"
          >
            返回第一页
          </Link>
        </div>
      ) : null}
    </div>
  );
}

function ModelRow({ model }: { model: OpsModelItem }) {
  return (
    <Table.Row id={model.id}>
      <Table.Cell>
        <Link
          href={`/ops/models/${encodeURIComponent(model.id)}`}
          className="font-medium text-accent underline-offset-4 hover:underline"
        >
          {model.model_name}
        </Link>
      </Table.Cell>
      <Table.Cell>{model.provider}</Table.Cell>
      <Table.Cell>
        <OpsStatusChip label={modelStatusLabel(model.status)} tone={modelStatusTone(model.status)} />
      </Table.Cell>
      <Table.Cell>{model.context_window.toLocaleString("en-US")}</Table.Cell>
      <Table.Cell>{model.max_output_tokens.toLocaleString("en-US")}</Table.Cell>
      <Table.Cell>
        <span className="text-sm text-muted">{priceSummary(model.current_price)}</span>
      </Table.Cell>
      <Table.Cell>
        <span className="text-sm text-muted">{formatTime(model.updated_at)}</span>
      </Table.Cell>
    </Table.Row>
  );
}
