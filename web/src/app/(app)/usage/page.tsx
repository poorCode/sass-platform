import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("usage")?.title,
};

/**
 * Placeholder: the 用量查询 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function UsagePage() {
  return (
    <PageContainer width="wide">
      <TitledCard title="用量查询">
        <p className="text-sm leading-6 text-muted">
          用量趋势、模型排行与导出将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
