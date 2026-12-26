import type { ReactNode } from "react";
import { EmptyState, TitledCard } from "@/components/ui";

/**
 * 403 no-permission card (console-ia §7: 403 → 无权限说明页/卡). Rendered in
 * place of a page's content when the API rejects the read with 403 forbidden.
 */
export function ForbiddenCard({
  title = "没有权限",
  description = "当前角色没有权限查看或执行此操作，请联系组织所有者或管理员。",
  action,
}: {
  title?: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <TitledCard title={title} data-testid="forbidden-card">
      <EmptyState title="无权限访问" description={description} action={action} />
    </TitledCard>
  );
}
