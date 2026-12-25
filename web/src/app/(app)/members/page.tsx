import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("members")?.title,
};

/**
 * Placeholder: the 成员与组织 page content arrives with IMP-14 (W2 控制台业务页面).
 */
export default function MembersPage() {
  return (
    <PageContainer width="narrow">
      <TitledCard title="成员与组织">
        <p className="text-sm leading-6 text-muted">
          成员、邀请与组织设置将在业务页面接入。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
