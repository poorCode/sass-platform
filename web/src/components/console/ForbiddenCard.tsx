import type { ReactNode } from "react";
import { CopyButton, EmptyState, TitledCard } from "@/components/ui";

/**
 * 403 no-permission card (console-ia §7: 403 → 无权限说明页/卡). Rendered in
 * place of a page's content when the API rejects the read with 403: shows the
 * server/user-facing message (e.g. organization_suspended) and the copyable
 * request_id when available.
 */
export function ForbiddenCard({
  title = "没有权限",
  description = "当前角色没有权限查看或执行此操作，请联系组织所有者或管理员。",
  message,
  requestId,
  action,
}: {
  title?: string;
  description?: string;
  /** Server/user-facing error message overriding the generic description. */
  message?: string | null;
  requestId?: string | null;
  action?: ReactNode;
}) {
  return (
    <TitledCard title={title} data-testid="forbidden-card">
      <EmptyState
        title="无权限访问"
        description={
          message ? (
            <>
              <span className="block">{message}</span>
              {requestId ? (
                <span className="mt-2 inline-flex items-center gap-1.5">
                  <span>request_id:</span>
                  <code
                    className="select-all rounded bg-default px-1.5 py-0.5 font-mono text-xs text-foreground"
                    data-testid="request-id"
                  >
                    {requestId}
                  </code>
                  <CopyButton value={requestId} copyLabel="复制 request_id" variant="ghost" />
                </span>
              ) : null}
            </>
          ) : (
            description
          )
        }
        action={action}
      />
    </TitledCard>
  );
}
