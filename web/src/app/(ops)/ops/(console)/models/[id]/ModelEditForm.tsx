"use client";

import { useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Button, Card } from "@heroui/react";
import { FormField, showSuccessToast } from "@/components/ui";
import { ModalitiesField, OpsErrorAlert, useOpsSession } from "@/components/ops";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import {
  buildModelPatchPayload,
  validateModelForm,
  type ModelFormValues,
  type OpsModelItem,
 opsUserFacingError,
} from "@/lib/opsModel";

function initialValues(model: OpsModelItem): ModelFormValues {
  return {
    model_name: model.model_name,
    provider: model.provider,
    router_model_id: model.router_model_id,
    modalities: model.modalities ?? [],
    context_window: String(model.context_window),
    max_output_tokens: String(model.max_output_tokens),
  };
}

/**
 * Model basic info edit form (ops-console §5): model_name is read-only;
 * provider, router_model_id, modalities, context_window and
 * max_output_tokens are editable with the optimistic-lock `version`. Success
 * shows a Toast and refreshes the server data.
 */
export function ModelEditForm({
  model,
  onUpdated,
}: {
  model: OpsModelItem;
  onUpdated?: (updated: OpsModelItem) => void;
}) {
  const router = useRouter();
  const { csrfToken } = useOpsSession();
  const [values, setValues] = useState<ModelFormValues>(() => initialValues(model));
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);

  const setField = <K extends keyof ModelFormValues>(key: K, value: ModelFormValues[K]) => {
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
    if (submitting) return;
    const errors = validateModelForm(values);
    const editableErrors: Record<string, string> = { ...errors };
    delete editableErrors.model_name;
    setFieldErrors(editableErrors);
    if (Object.keys(editableErrors).length > 0) {
      setError({ message: "请修正表单中标红的字段", requestId: null });
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const updated = await opsRequestJson<OpsModelItem>(
        `/models/${encodeURIComponent(model.id)}`,
        {
          method: "PATCH",
          csrfToken,
          body: buildModelPatchPayload(values, model.version),
        },
      );
      if (updated && typeof updated.version === "number") {
        onUpdated?.(updated);
      }
      showSuccessToast("模型已保存");
      router.refresh();
    } catch (err) {
      if (isApiError(err) && err.status === 401) {
        router.replace("/ops/login");
        router.refresh();
        return;
      }
      if (isApiError(err) && err.param && err.param !== "modalities" && err.param in values) {
        setFieldErrors((prev) => ({ ...prev, [err.param as string]: err.message }));
      }
      const info = opsUserFacingError(err);
      setError({ message: info.message, requestId: info.requestId });
      if (isApiError(err) && err.status === 409) {
        router.refresh();
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Card.Content>
      <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
        <FormField
          label="模型名称（model_name）"
          name="model_name"
          value={values.model_name}
          onValueChange={() => {}}
          description="创建后不可修改。"
          isDisabled
        />
        <FormField
          label="提供方（provider）"
          name="provider"
          value={values.provider}
          onValueChange={(value) => setField("provider", value)}
          error={fieldErrors.provider}
          isRequired
          isDisabled={submitting}
        />
        <FormField
          label="路由模型 ID（router_model_id）"
          name="router_model_id"
          value={values.router_model_id}
          onValueChange={(value) => setField("router_model_id", value)}
          error={fieldErrors.router_model_id}
          isRequired
          isDisabled={submitting}
        />
        <ModalitiesField
          value={values.modalities}
          onChange={(next) => setField("modalities", next)}
          error={fieldErrors.modalities}
          isDisabled={submitting}
        />
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField
            label="上下文窗口（context_window）"
            name="context_window"
            value={values.context_window}
            onValueChange={(value) => setField("context_window", value)}
            error={fieldErrors.context_window}
            isRequired
            isDisabled={submitting}
          />
          <FormField
            label="输出上限（max_output_tokens）"
            name="max_output_tokens"
            value={values.max_output_tokens}
            onValueChange={(value) => setField("max_output_tokens", value)}
            error={fieldErrors.max_output_tokens}
            isRequired
            isDisabled={submitting}
          />
        </div>
        {error ? <OpsErrorAlert message={error.message} requestId={error.requestId} /> : null}
        <div>
          <Button type="submit" isPending={submitting} isDisabled={submitting}>
            {submitting ? "保存中…" : "保存基本信息"}
          </Button>
        </div>
      </form>
    </Card.Content>
  );
}
