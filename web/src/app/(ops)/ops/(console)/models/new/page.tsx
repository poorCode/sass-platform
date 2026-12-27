import type { Metadata } from "next";
import Link from "next/link";
import { TitledCard } from "@/components/ui";
import { NewModelForm } from "./NewModelForm";

export const metadata: Metadata = {
  title: "新建模型",
};

// Served behind the `(console)` ops session guard, so navigation blocks. A
// layout's `instant = false` does not cover child pages; opt this segment out
// of instant-navigation validation itself.
export const instant = false;

/**
 * `/ops/models/new` (ops-console §5): create a model (`status` fixed active);
 * success navigates to the detail page, validation errors render inline with
 * a copyable request_id.
 */
export default function OpsNewModelPage() {
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-1">
        <Link
          href="/ops/models"
          className="w-fit text-sm font-medium text-accent underline-offset-4 hover:underline"
        >
          ← 返回模型列表
        </Link>
        <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
          新建模型
        </h1>
      </div>
      <div className="max-w-[720px]">
        <TitledCard title="基本信息">
          <NewModelForm />
        </TitledCard>
      </div>
    </div>
  );
}
