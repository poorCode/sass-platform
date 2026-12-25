import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("projects")?.title,
};

/**
 * Placeholder: the 项目 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function ProjectsPage() {
  return (
    <PageContainer width="narrow">
      <TitledCard title="项目">
        <p className="text-sm leading-6 text-muted">
          项目的新建、归档与删除将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
