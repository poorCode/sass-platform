import type { Metadata } from "next";
import Link from "next/link";
import { Card } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { OpsStatusChip } from "@/components/ops";
import { ApiError } from "@/lib/errors";
import { formatTime } from "@/lib/format";
import {
  modelStatusLabel,
  modelStatusTone,
  ptMultiplierSummary,
  type OpsModelItem,
} from "@/lib/opsModel";
import { opsPageFetch } from "@/lib/opsSession";
import { ModelDetailClient } from "./ModelDetailClient";

type ModelDetailPageProps = {
  params: Promise<{ id: string }>;
};

async function loadModel(id: string): Promise<OpsModelItem | "not_found"> {
  try {
    return await opsPageFetch<OpsModelItem>(`/models/${encodeURIComponent(id)}`);
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) {
      return "not_found";
    }
    throw error;
  }
}

export async function generateMetadata({ params }: ModelDetailPageProps): Promise<Metadata> {
  const { id } = await params;
  const model = await loadModel(id);
  return { title: model === "not_found" ? "模型不存在" : model.model_name };
}

// Request-time page: route params, ops session cookie and the model detail
// are read on every request, so navigation blocks. A layout's `instant = false`
// does not cover child pages; opt this segment out of instant-navigation
// validation itself.
export const instant = false;

/**
 * `/ops/models/[id]` (ops-console §5): basic info edit (model_name read-only),
 * legal status transition buttons (confirmed for deprecated/retired with the
 * 30-day notice rule and deprecated_at), and the append-only price versions
 * table with an add-price-version dialog.
 */
export default async function OpsModelDetailPage({ params }: ModelDetailPageProps) {
  const { id } = await params;
  const model = await loadModel(id);

  if (model === "not_found") {
    return (
      <div className="flex flex-col gap-4">
        <Link
          href="/ops/models"
          className="w-fit text-sm font-medium text-accent underline-offset-4 hover:underline"
        >
          ← 返回模型列表
        </Link>
        <TitledCard title="模型不存在">
          <Card.Content>
            <EmptyState
              title="未找到该模型"
              description="模型 ID 不存在或已被删除，请返回模型列表重新选择。"
            />
          </Card.Content>
        </TitledCard>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <Link
          href="/ops/models"
          className="w-fit text-sm font-medium text-accent underline-offset-4 hover:underline"
        >
          ← 返回模型列表
        </Link>
        <div className="flex flex-wrap items-center gap-2.5">
          <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
            {model.model_name}
          </h1>
          <OpsStatusChip
            label={modelStatusLabel(model.status)}
            tone={modelStatusTone(model.status)}
          />
          <span className="text-xs text-muted">版本 {model.version}</span>
        </div>
        <p className="text-sm text-muted">
          创建于 {formatTime(model.created_at)} · 更新于 {formatTime(model.updated_at)}
          {model.deprecated_at ? ` · 弃用时间 ${formatTime(model.deprecated_at)}` : ""}
        </p>
        <p className="text-sm text-muted" data-testid="model-pt-multiplier">
          pt 倍率：
          <span className="font-medium text-foreground">
            {ptMultiplierSummary(model.pt_multiplier_micro)}
          </span>
        </p>
      </div>

      <ModelDetailClient model={model} />
    </div>
  );
}
