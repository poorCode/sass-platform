"use client";

import { useState } from "react";
import { Button, Card } from "@heroui/react";
import {
  AlertDialog,
  Spinner,
  ErrorAlert,
} from "@/components/ui";
import {
  useOpsAction,
} from "@/components/ops";
import type { OpsOrgItem } from "@/lib/opsModel";

/**
 * Suspend / resume Organization buttons (ops-console §5). Suspending is
 * confirmed via AlertDialog and explains the impact: blocks console login and
 * all API calls for the Organization (recoverable). Success shows a Toast and
 * refreshes the page data.
 */
export function OrgActionButtons({ org }: { org: OpsOrgItem }) {
  const action = useOpsAction();
  const { pending: submitting, error } = action;
  const [confirmOpen, setConfirmOpen] = useState(false);

  const apply = async (kind: "suspend" | "resume") => {
    await action.run(
      () => action.request<OpsOrgItem>(`/orgs/${encodeURIComponent(org.id)}/${kind}`, { method: "POST" }),
      { successMessage: kind === "suspend" ? "Organization 已挂起" : "Organization 已恢复" },
    );
  };

  const isActive = org.status === "active";
  const isSuspended = org.status === "suspended";

  return (
    <Card role="group" aria-label="Organization 状态操作" className="w-full">
      <Card.Header>
        <Card.Title className="text-base">挂起 / 恢复</Card.Title>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        {isActive ? (
          <>
            <p className="text-sm leading-6 text-muted">
              挂起 Organization 后，该组织的全部成员将无法登录控制台，且所有 API 调用都会被拒绝；该操作可随时恢复。
            </p>
            <div>
              <Button variant="danger" isDisabled={submitting} onPress={() => setConfirmOpen(true)}>
                {submitting ? (
                  <>
                    <Spinner size="sm" label="提交中" />
                    提交中…
                  </>
                ) : (
                  "挂起 Organization"
                )}
              </Button>
            </div>
          </>
        ) : null}
        {isSuspended ? (
          <>
            <p className="text-sm leading-6 text-muted">
              该 Organization 当前已挂起：成员无法登录，所有 API 调用被拒绝。恢复后将立即重新可用。
            </p>
            <div>
              <Button isDisabled={submitting} onPress={() => void apply("resume")}>
                {submitting ? (
                  <>
                    <Spinner size="sm" label="提交中" />
                    提交中…
                  </>
                ) : (
                  "恢复 Organization"
                )}
              </Button>
            </div>
          </>
        ) : null}
        {!isActive && !isSuspended ? (
          <p className="text-sm text-muted">当前状态不支持挂起或恢复操作。</p>
        ) : null}
        {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </Card.Content>
      <AlertDialog
        isOpen={confirmOpen}
        onOpenChange={setConfirmOpen}
        title="确认挂起该 Organization？"
        confirmLabel="确认挂起"
        confirmVariant="danger"
        status="danger"
        onConfirm={async () => {
          await apply("suspend");
        }}
      >
        <p className="text-sm leading-6 text-muted">
          挂起后 <strong className="text-foreground">{org.name}</strong>{" "}
          的所有成员将无法登录控制台，且该组织下的全部 API 调用都会被拒绝。可随时恢复。
        </p>
      </AlertDialog>
    </Card>
  );
}
