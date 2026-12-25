import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("docs")?.title,
};

/**
 * Placeholder: the 接入文档与错误码 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function DocsPage() {
  return (
    <PageContainer width="narrow">
      <TitledCard title="接入文档与错误码">
        <p className="text-sm leading-6 text-muted">
          接入文档、模型价格与错误码表将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
