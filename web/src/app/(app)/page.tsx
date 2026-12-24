import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("overview")?.title,
};

/**
 * Overview placeholder: the console shell is in place; the real overview
 * blocks arrive with the business pages.
 */
export default function OverviewPage() {
  return (
    <PageContainer width="wide">
      <TitledCard title="概览">
        <p className="text-sm leading-6 text-muted">
          控制台基座已就绪，概览内容将在后续接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
