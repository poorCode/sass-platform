import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("logs")?.title,
};

/**
 * Placeholder: the 调用记录 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function LogsPage() {
  return (
    <PageContainer width="wide">
      <TitledCard title="调用记录">
        <p className="text-sm leading-6 text-muted">
          调用记录列表与详情抽屉将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
