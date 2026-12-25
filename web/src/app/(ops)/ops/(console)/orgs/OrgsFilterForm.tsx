"use client";

import { useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Button, Label, ListBox, Select } from "@heroui/react";
import { FormField } from "@/components/ui";
import { orgStatusLabel } from "@/lib/opsModel";
import { buildQueryString } from "@/lib/query";

const ORG_STATUSES = ["active", "suspended"] as const;

/**
 * Status filter + search for `/ops/orgs`: submitting writes `?status=&q=`
 * into the URL (dropping any cursor) so the Server Component re-fetches.
 */
export function OrgsFilterForm({ status, q }: { status: string; q: string }) {
  const router = useRouter();
  const [statusValue, setStatusValue] = useState(status || "all");
  const [query, setQuery] = useState(q);

  const apply = (nextStatus: string, nextQuery: string) => {
    const next = buildQueryString({
      status: nextStatus === "all" ? "" : nextStatus,
      q: nextQuery.trim(),
    });
    router.push(next ? `/ops/orgs?${next}` : "/ops/orgs");
  };

  const onSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    apply(statusValue, query);
  };

  return (
    <form
      noValidate
      role="search"
      aria-label="筛选 Organization"
      onSubmit={onSubmit}
      className="flex flex-wrap items-end gap-3 rounded-2xl bg-surface p-3"
    >
      <Select
        className="w-[160px]"
        aria-label="状态筛选"
        selectedKey={statusValue}
        onSelectionChange={(key) => {
          if (key === null) return;
          const next = String(key);
          setStatusValue(next);
          apply(next, query);
        }}
      >
        <Label className="text-xs font-medium text-muted">状态</Label>
        <Select.Trigger>
          <Select.Value />
          <Select.Indicator />
        </Select.Trigger>
        <Select.Popover>
          <ListBox aria-label="状态选项">
            <ListBox.Item id="all" textValue="全部状态">
              全部状态
              <ListBox.ItemIndicator />
            </ListBox.Item>
            {ORG_STATUSES.map((value) => (
              <ListBox.Item key={value} id={value} textValue={orgStatusLabel(value)}>
                {orgStatusLabel(value)}
                <ListBox.ItemIndicator />
              </ListBox.Item>
            ))}
          </ListBox>
        </Select.Popover>
      </Select>
      <FormField
        label="搜索名称或 ID"
        name="q"
        type="search"
        placeholder="输入 Organization 名称或 ID"
        value={query}
        onValueChange={setQuery}
        className="w-[260px] max-w-full"
      />
      <Button type="submit" size="sm">
        搜索
      </Button>
      {status || q ? (
        <Button
          type="button"
          size="sm"
          variant="ghost"
          onPress={() => {
            setStatusValue("all");
            setQuery("");
            router.push("/ops/orgs");
          }}
        >
          清除筛选
        </Button>
      ) : null}
    </form>
  );
}
