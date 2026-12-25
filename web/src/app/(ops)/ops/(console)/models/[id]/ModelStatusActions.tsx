"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card } from "@heroui/react";
import { AlertDialog, Spinner, showSuccessToast } from "@/components/ui";
import { OpsErrorAlert, useOpsSession } from "@/components/ops";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import {
  modelStatusLabel,
  modelTransitions,
  transitionConfirmCopy,
  type ModelStatus,
  type ModelTransition,
  type OpsModelItem,
 opsUserFacingError,
} from "@/lib/opsModel";

/**
 * Model status transition button group (ops-console §5): only legal
 * transitions from the current status are shown (active↔disabled,
 * active→deprecated, deprecated→active|retired; retired is terminal).
 * `→deprecated` and `→retired` require an AlertDialog confirmation; retired
 * explains the 30-day notice constraint and `deprecated_at`. Success shows a
 * Toast and refreshes the server data (so the new version is picked up).
 */
export function ModelStatusActions({
  model,
  onUpdated,
}: {
  model: OpsModelItem;
  onUpdated?: (updated: OpsModelItem) => void;
}) {
  const router = useRouter();
  const { csrfToken } = useOpsSession();
  const [submitting, setSubmitting] = useState<ModelStatus | null>(null);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const [confirming, setConfirming] = useState<{
    transition: ModelTransition;
    copy: { title: string; body: string };
  } | null>(null);

  const transitions = modelTransitions(model.status);

  const applyStatus = async (transition: ModelTransition): Promise<boolean> => {
    if (submitting) return false;
    setSubmitting(transition.to);
    setError(null);
    try {
      const updated = await opsRequestJson<OpsModelItem>(
        `/models/${encodeURIComponent(model.id)}/status`,
        {
          method: "POST",
          csrfToken,
          body: { status: transition.to, version: model.version },
        },
      );
      if (updated && typeof updated.version === "number") {
        onUpdated?.(updated);
      }
      showSuccessToast(`状态已更新为「${modelStatusLabel(transition.to)}」`);
      router.refresh();
      return true;
    } catch (err) {
      if (isApiError(err) && err.status === 401) {
        router.replace("/ops/login");
        router.refresh();
        return true;
      }
      const info = opsUserFacingError(err);
      setError({ message: info.message, requestId: info.requestId });
      if (isApiError(err) && err.status === 409) {
        // A stale version: refresh so the latest status/version is shown.
        router.refresh();
      }
      return false;
    } finally {
      setSubmitting(null);
    }
  };

  const onPressTransition = (transition: ModelTransition) => {
    const copy = transitionConfirmCopy(model.status, transition.to);
    if (copy) {
      setConfirming({ transition, copy });
      return;
    }
    void applyStatus(transition);
  };

  return (
    <Card className="w-full">
      <Card.Header className="flex flex-wrap items-center justify-between gap-2">
        <Card.Title className="text-base">状态切换</Card.Title>
        <span className="text-sm text-muted">
          当前状态：{modelStatusLabel(model.status)}
          {model.deprecated_at ? `（弃用时间 ${model.deprecated_at}）` : ""}
        </span>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        {transitions.length === 0 ? (
          <p className="text-sm text-muted">
            模型已退役（retired），为终态，不可再进行状态切换。
          </p>
        ) : (
          <div className="flex flex-wrap items-center gap-2" role="group" aria-label="状态切换操作">
            {transitions.map((transition) => (
              <Button
                key={transition.to}
                size="sm"
                variant={transition.danger ? "danger" : transition.to === "deprecated" ? "secondary" : "tertiary"}
                isDisabled={submitting !== null}
                onPress={() => onPressTransition(transition)}
              >
                {submitting === transition.to ? (
                  <>
                    <Spinner size="sm" label="提交中" />
                    提交中…
                  </>
                ) : (
                  transition.label
                )}
              </Button>
            ))}
          </div>
        )}
        {model.status === "deprecated" ? (
          <p className="text-xs leading-5 text-muted">
            退役需距弃用时间（deprecated_at）满 30 天公告期；不足 30 天将被服务端拒绝
            （retire_too_early，无法绕过，紧急下架请使用停用）。
          </p>
        ) : null}
        {error ? <OpsErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </Card.Content>
      <AlertDialog
        isOpen={confirming !== null}
        onOpenChange={(open) => {
          if (!open) setConfirming(null);
        }}
        title={confirming?.copy.title ?? ""}
        confirmLabel={confirming?.transition.label ?? "确认"}
        confirmVariant={confirming?.transition.danger ? "danger" : "primary"}
        status={confirming?.transition.danger ? "danger" : "warning"}
        onConfirm={async () => {
          if (!confirming) return;
          await applyStatus(confirming.transition);
        }}
      >
        <p className="text-sm leading-6 text-muted">{confirming?.copy.body}</p>
      </AlertDialog>
    </Card>
  );
}

