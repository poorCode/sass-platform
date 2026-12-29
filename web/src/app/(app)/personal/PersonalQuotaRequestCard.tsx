"use client";

import { useState } from "react";
import { Button } from "@heroui/react";
import {
  AlertDialog,
  EmptyState,
  FormField,
  Modal,
  Pagination,
  Spinner,
  TitledCard,
  ErrorAlert,
} from "@/components/ui";
import { PlusIcon } from "@/components/icons";
import {
  StatusChip,
  useConsoleAction,
} from "@/components/console";
import { cursorPager } from "@/lib/cursorPagination";
import {
  parseQuotaRequestAmount,
  pendingQuotaRequestFor,
  quotaRequestStatusLabel,
  quotaRequestStatusTone,
  quotaRequestToDisplay,
  QUOTA_REQUEST_REASON_MAX,
  validateQuotaRequestForm,
} from "@/lib/quotaRequestModel";
import {
  personalQuotaRequestPageHref,
  type PersonalPageQuery,
} from "@/lib/personalUsageModel";
import type { QuotaRequestItem } from "@/lib/consoleTypes";

/**
 * 提额申请 surface on `/personal` (console-ia §5.9, GLOSSARY.md Quota Request):
 * the 「申请提额」 button (hidden while a pending request exists, replaced by a
 * 待审批 summary + 「取消申请」 confirm) and the 「我的申请」 history list
 * (status chip, requested amount, created/decided time, decision note) with
 * cursor paging. Any active role manages only their own requests.
 */
export function PersonalQuotaRequestCard({
  requests,
  nextCursor,
  cursorTrail,
  pageQuery,
}: {
  requests: QuotaRequestItem[];
  nextCursor: string | null;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  cursorTrail: string[];
  /** The page's current range/granularity/model query state, preserved by
   * the history pagination links. */
  pageQuery: PersonalPageQuery;
}) {
  const pager = cursorPager(cursorTrail, nextCursor);
  const pageHrefs = Array.from({ length: pager.totalPages }, (_, index) =>
    personalQuotaRequestPageHref(pageQuery, pager.cursorForPage(index + 1)),
  );
  const action = useConsoleAction();
  const pending = pendingQuotaRequestFor(requests);
  const [applyOpen, setApplyOpen] = useState(false);
  const [cancelOpen, setCancelOpen] = useState(false);
  const pendingCancel = action.pending;
  const cancelError = action.error;

  const cancelRequest = async () => {
    if (!pending) return;
    const outcome = await action.run(
      () =>
        action.request<QuotaRequestItem>(
          `/personal/quota-requests/${encodeURIComponent(pending.request_id)}/cancel`,
          { method: "POST" },
        ),
      { successMessage: "提额申请已取消" },
    );
    if (outcome.ok || outcome.kind === "session_expired") setCancelOpen(false);
    if (!outcome.ok && outcome.kind === "error") {
      // Keep the AlertDialog open; the error is rendered inline inside it.
      throw new Error("cancel failed");
    }
  };

  const pendingDisplay = pending ? quotaRequestToDisplay(pending) : null;

  return (
    <>
      <TitledCard
        title="提额申请"
        data-testid="personal-quota-request-card"
        headerAction={
          pending ? (
            <StatusChip
              label={quotaRequestStatusLabel(pending.status)}
              tone={quotaRequestStatusTone(pending.status)}
              data-testid="personal-quota-request-pending-status"
            />
          ) : (
            <Button size="sm" variant="primary" onPress={() => setApplyOpen(true)}>
              <PlusIcon className="size-4" />
              申请提额
            </Button>
          )
        }
      >
        <div className="flex flex-col gap-4">
          {pending && pendingDisplay ? (
            <div
              data-testid="personal-quota-request-pending"
              className="flex flex-col gap-3 rounded-xl bg-default/60 p-3 text-sm"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="font-medium text-foreground">
                  {`已提交申请，期望额度 ${pendingDisplay.requestedText}`}
                </p>
                <Button size="sm" variant="danger-soft" onPress={() => setCancelOpen(true)}>
                  取消申请
                </Button>
              </div>
              <p className="text-xs leading-5 text-muted">
                {`提交时间：${pendingDisplay.createdText} · 等待组织 Owner/Admin 审批；审批通过后额度会立即设为申请值。`}
              </p>
              <p className="break-words text-xs leading-5 text-muted">{`理由：${pending.reason}`}</p>
              {cancelError && !cancelOpen ? (
                <ErrorAlert message={cancelError.message} requestId={cancelError.requestId} />
              ) : null}
            </div>
          ) : (
            <p className="text-sm leading-6 text-muted">
              个人额度不够时可提交提额申请（同一时间只能有一条待审批申请），由组织 Owner/Admin 审批；审批通过后个人额度立即变为申请额度。
            </p>
          )}

          <div className="flex flex-col gap-2">
            <h3 className="text-sm font-semibold leading-5 text-foreground">
              {`我的申请${requests.length > 0 ? `（${requests.length}）` : ""}`}
            </h3>
            {requests.length === 0 ? (
              <div className="rounded-2xl bg-surface">
                <EmptyState
                  title="还没有提额申请"
                  description="点击「申请提额」填写期望额度与理由，提交后在这里查看审批结果。"
                />
              </div>
            ) : (
              <ul
                data-testid="personal-quota-request-history"
                className="flex flex-col divide-y divide-separator rounded-xl border border-separator"
              >
                {requests.map((item) => {
                  const d = quotaRequestToDisplay(item);
                  return (
                    <li
                      key={item.request_id}
                      data-testid={`personal-quota-request-${item.request_id}`}
                      className="flex flex-col gap-1.5 p-3 text-sm"
                    >
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="flex items-center gap-2">
                          <StatusChip label={d.statusLabel} tone={d.statusTone} />
                          <span className="font-medium text-foreground">
                            {`期望额度 ${d.requestedText}`}
                          </span>
                        </span>
                        <span className="text-xs text-muted">{`提交于 ${d.createdText}`}</span>
                      </div>
                      <p className="break-words text-xs leading-5 text-muted">{`理由：${d.reason}`}</p>
                      {item.decided_at || d.decisionNote ? (
                        <p className="flex flex-wrap gap-x-2 text-xs leading-5 text-muted">
                          {item.decided_at ? <span>{`决定时间：${d.decidedText}`}</span> : null}
                          {d.decisionNote ? (
                            <span className="break-words text-foreground">{`审批备注：${d.decisionNote}`}</span>
                          ) : null}
                        </p>
                      ) : null}
                    </li>
                  );
                })}
              </ul>
            )}
            <Pagination
              totalPages={pager.totalPages}
              page={pager.page}
              pageHrefs={pageHrefs}
              ariaLabel="提额申请记录分页"
            />
          </div>
        </div>
      </TitledCard>

      {applyOpen ? (
        <ApplyQuotaRequestDialog
          onOpenChange={setApplyOpen}
          onCreated={() => setApplyOpen(false)}
        />
      ) : null}

      <AlertDialog
        isOpen={cancelOpen}
        onOpenChange={(open) => {
          if (!pendingCancel) {
            setCancelOpen(open);
            if (!open) action.clearError();
          }
        }}
        title="确认取消提额申请？"
        confirmLabel="确认取消申请"
        confirmVariant="danger"
        status="danger"
        isDismissDisabled={pendingCancel}
        onConfirm={cancelRequest}
      >
        <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
          {pendingDisplay ? (
            <p>
              {`将取消期望额度为 ${pendingDisplay.requestedText} 的待审批申请；取消后可重新提交。`}
            </p>
          ) : null}
          {pendingCancel ? <Spinner size="sm" label="提交中" /> : null}
          {cancelError ? (
            <ErrorAlert message={cancelError.message} requestId={cancelError.requestId} />
          ) : null}
        </div>
      </AlertDialog>
    </>
  );
}

/**
 * 「申请提额」 dialog: 期望额度（pt，> 0，最多 6 位小数 → micro-pt）+ 理由
 * （必填，≤500 字符带计数）→ POST /personal/quota-requests → Toast + refresh.
 */
function ApplyQuotaRequestDialog({
  onOpenChange,
  onCreated,
}: {
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [amount, setAmount] = useState("");
  const [reason, setReason] = useState("");
  const [fieldErrors, setFieldErrors] = useState<{ requested_pt?: string; reason?: string }>({});
  const reasonLength = [...reason].length;

  const submit = async () => {
    const errors = validateQuotaRequestForm({ requested_pt: amount, reason });
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) return;
    const parsed = parseQuotaRequestAmount(amount);
    if (parsed.error) return;
    const outcome = await action.run(
      () =>
        action.request<QuotaRequestItem>("/personal/quota-requests", {
          method: "POST",
          body: { requested_pt_micro: parsed.micro, reason: reason.trim() },
        }),
      { successMessage: "提额申请已提交", onSuccess: () => onCreated() },
    );
    if (outcome.kind === "error") {
      const { param, message } = outcome.error;
      if (param === "requested_pt_micro") setFieldErrors({ requested_pt: message });
      if (param === "reason") setFieldErrors({ reason: message });
    }
    if (outcome.kind === "session_expired") onOpenChange(false);
  };

  return (
    <Modal
      isOpen
      onOpenChange={(open) => {
        if (!submitting) onOpenChange(open);
      }}
      title="申请提额"
      description="填写期望的月度个人额度与理由；审批通过后额度立即变为申请值（不能审批自己的申请）。"
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="提交中" />
                提交中…
              </>
            ) : (
              "提交申请"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <FormField
          label="期望额度（pt）"
          name="requested-pt"
          placeholder="300.00"
          value={amount}
          onValueChange={(next) => {
            setAmount(next);
            setFieldErrors((prev) => ({ ...prev, requested_pt: undefined }));
            action.clearError();
          }}
          error={fieldErrors.requested_pt}
          description="单位 pt（1 pt = 1 USD 的微单位），必须大于 0，最多 6 位小数。"
          isRequired
          isDisabled={submitting}
        />
        <div className="flex flex-col gap-1">
          <FormField
            label="理由"
            name="quota-request-reason"
            multiline
            placeholder="说明为什么需要更多额度，例如：批量任务需要更多预算"
            value={reason}
            onValueChange={(next) => {
              setReason(next);
              setFieldErrors((prev) => ({ ...prev, reason: undefined }));
              action.clearError();
            }}
            error={fieldErrors.reason}
            isRequired
            isDisabled={submitting}
          />
          <p
            data-testid="quota-request-reason-count"
            className={reasonLength > QUOTA_REQUEST_REASON_MAX ? "text-xs text-danger" : "text-xs text-muted"}
          >
            {`${reasonLength} / ${QUOTA_REQUEST_REASON_MAX}`}
          </p>
        </div>
        {error && !fieldErrors.requested_pt && !fieldErrors.reason ? (
          <ErrorAlert message={error.message} requestId={error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}
