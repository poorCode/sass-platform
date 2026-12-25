"use client";

import { useState } from "react";
import { Button, Card, Table } from "@heroui/react";
import { EmptyState, TitledCard } from "@/components/ui";
import { formatMoney, formatTime } from "@/lib/format";
import { optionalPriceText, type OpsModelItem } from "@/lib/opsModel";
import { AddPriceDialog } from "./AddPriceDialog";

/**
 * Price versions table + "新增价格版本" dialog (ops-console §5): versions are
 * append-only (never edited/deleted), each covering the half-open interval
 * `[effective_from, effective_to)`.
 */
export function PriceVersionsCard({ model }: { model: OpsModelItem }) {
  const [dialogOpen, setDialogOpen] = useState(false);
  const prices = model.prices ?? [];

  return (
    <TitledCard
      title="价格版本"
      headerAction={
        <Button size="sm" onPress={() => setDialogOpen(true)}>
          新增价格版本
        </Button>
      }
    >
      <Card.Content className="flex flex-col gap-3 px-0 pb-0">
        <p className="px-4 text-xs leading-5 text-muted">
          价格版本只增不改、不可删除；每个版本覆盖半开区间 [effective_from, effective_to)，金额为每 1M
          token 的整数微单位（$1 = 1,000,000 微单位）。
        </p>
        {prices.length === 0 ? (
          <EmptyState
            title="暂无价格版本"
            description="点击右上角「新增价格版本」添加首个生效价格。"
          />
        ) : (
          <Table>
            <Table.ScrollContainer>
              <Table.Content aria-label="价格版本列表" className="min-w-[860px]">
                <Table.Header>
                  <Table.Column isRowHeader>生效区间</Table.Column>
                  <Table.Column>输入 / 1M</Table.Column>
                  <Table.Column>输出 / 1M</Table.Column>
                  <Table.Column>缓存读取</Table.Column>
                  <Table.Column>缓存写入</Table.Column>
                  <Table.Column>推理</Table.Column>
                </Table.Header>
                <Table.Body>
                  {prices.map((price) => (
                    <Table.Row key={price.id} id={price.id}>
                      <Table.Cell>
                        <span className="text-sm">
                          {formatTime(price.effective_from)} →{" "}
                          {price.effective_to ? formatTime(price.effective_to) : "至今"}
                        </span>
                      </Table.Cell>
                      <Table.Cell>{formatMoney(price.input_price)}</Table.Cell>
                      <Table.Cell>{formatMoney(price.output_price)}</Table.Cell>
                      <Table.Cell>{optionalPriceText(price.cache_read_price)}</Table.Cell>
                      <Table.Cell>{optionalPriceText(price.cache_write_price)}</Table.Cell>
                      <Table.Cell>{optionalPriceText(price.reasoning_price)}</Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table.Content>
            </Table.ScrollContainer>
          </Table>
        )}
      </Card.Content>
      <AddPriceDialog
        modelId={model.id}
        isOpen={dialogOpen}
        onOpenChange={setDialogOpen}
      />
    </TitledCard>
  );
}
