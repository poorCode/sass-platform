import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("keys")?.title,
};

/**
 * Placeholder: the API Key 管理 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function KeysPage() {
  return (
    <PageContainer width="wide">
      <TitledCard title="API Key 管理">
        <p className="text-sm leading-6 text-muted">
          项目 API Key 的创建、轮换与吊销将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
