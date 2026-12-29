"use client";

import { useState, type FormEvent } from "react";
import { Button, Card } from "@heroui/react";
import {
  FormField,
  Spinner,
  ErrorAlert,
} from "@/components/ui";
import {
  useOpsAction,
} from "@/components/ops";
import { formatTokens } from "@/lib/format";
import {
  buildQuotaPayload,
  quotaFormFromResponse,
  validateQuotaForm,
  type OpsQuotaResponse,
  type QuotaFormValues,
} from "@/lib/opsModel";

const EMPTY_QUOTA: QuotaFormValues = {
  rpm: "",
  tpm: "",
  concurrency: "",
  monthly_token_quota: "",
};

/**
 * Quota edit form (ops-console §5): the four dimensions (RPM / TPM /
 * concurrency / monthly token quota) with the optimistic `project_version`.
 * A stale version is a 409 conflict surfaced inline with its request_id.
 * Success shows a Toast and refreshes the page data.
 */
export function QuotaEditForm({
  projectId,
  projectName,
  quota,
}: {
  projectId: string;
  projectName: string;
  quota: OpsQuotaResponse | null;
}) {
  const action = useOpsAction();
  const { pending: submitting, error } = action;
  const [values, setValues] = useState<QuotaFormValues>(() =>
    quota ? quotaFormFromResponse(quota) : EMPTY_QUOTA,
  );
  const [projectVersion, setProjectVersion] = useState<number>(quota?.project_version ?? 0);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});

  const setField = <K extends keyof QuotaFormValues>(key: K, value: QuotaFormValues[K]) => {
    setValues((prev) => ({ ...prev, [key]: value }));
    setFieldErrors((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  };

  const onSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting || !quota) return;
    const errors = validateQuotaForm(values);
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      action.reportError("请修正表单中标红的字段");
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<OpsQuotaResponse>(`/projects/${encodeURIComponent(projectId)}/quota`, {
          method: "PATCH",
          body: buildQuotaPayload(values, projectVersion),
        }),
      {
        successMessage: "配额已更新",
        onSuccess: (updated) => {
          if (updated && typeof updated.project_version === "number") {
            setProjectVersion(updated.project_version);
          }
        },
      },
    );
    if (outcome.kind === "error" && outcome.error.param && outcome.error.param in values) {
      const { param, message } = outcome.error;
      setFieldErrors((prev) => ({ ...prev, [param as string]: message }));
    }
  };

  if (!quota) {
    return (
      <Card role="group" aria-label="配额编辑">
        <Card.Header>
          <Card.Title className="text-base">配额编辑</Card.Title>
        </Card.Header>
        <Card.Content>
          <p className="text-sm text-muted">
            无法加载项目 {projectName}（{projectId}）的当前配额，请刷新页面重试。
          </p>
        </Card.Content>
      </Card>
    );
  }

  return (
    <Card role="group" aria-label="配额编辑">
      <Card.Header className="flex flex-wrap items-center justify-between gap-2">
        <Card.Title className="text-base">配额编辑 · {projectName}</Card.Title>
        <span className="text-xs text-muted">
          项目版本 {projectVersion} · 近 30 天峰值：{formatTokens(quota.peak_requests_30d)} 次请求 /{" "}
          {formatTokens(quota.peak_tokens_30d)} tokens（按日峰值）
        </span>
      </Card.Header>
      <Card.Content>
        <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
          <p className="text-xs leading-5 text-muted">
            配额修改即时生效（降配额不会中断进行中的请求）；提交时携带 project_version
            乐观锁，若已被他人修改会返回冲突提示。
          </p>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <FormField
              label="RPM（每分钟请求数）"
              name="rpm"
              placeholder="如 600"
              value={values.rpm}
              onValueChange={(value) => setField("rpm", value)}
              error={fieldErrors.rpm}
              isRequired
              isDisabled={submitting}
            />
            <FormField
              label="TPM（每分钟 token 数）"
              name="tpm"
              placeholder="如 200000"
              value={values.tpm}
              onValueChange={(value) => setField("tpm", value)}
              error={fieldErrors.tpm}
              isRequired
              isDisabled={submitting}
            />
            <FormField
              label="并发数"
              name="concurrency"
              placeholder="如 50"
              value={values.concurrency}
              onValueChange={(value) => setField("concurrency", value)}
              error={fieldErrors.concurrency}
              isRequired
              isDisabled={submitting}
            />
            <FormField
              label="月度 token 额度（0 表示不限）"
              name="monthly_token_quota"
              placeholder="如 10000000"
              value={values.monthly_token_quota}
              onValueChange={(value) => setField("monthly_token_quota", value)}
              error={fieldErrors.monthly_token_quota}
              isRequired
              isDisabled={submitting}
            />
          </div>
          {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
          <div>
            <Button type="submit" isDisabled={submitting}>
              {submitting ? (
                <>
                  <Spinner size="sm" label="保存中" />
                  保存中…
                </>
              ) : (
                "保存配额"
              )}
            </Button>
          </div>
        </form>
      </Card.Content>
    </Card>
  );
}
