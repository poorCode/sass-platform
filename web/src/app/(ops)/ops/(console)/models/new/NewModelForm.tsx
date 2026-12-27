"use client";

import { useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Button, Card } from "@heroui/react";
import { FormField } from "@/components/ui";
import { ModalitiesField, OpsErrorAlert, useOpsSession } from "@/components/ops";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import {
  EMPTY_MODEL_FORM,
  buildModelPayload,
  opsUserFacingError,
  validateModelForm,
  type ModelFormValues,
  type OpsModelItem,
} from "@/lib/opsModel";

/**
 * Create model form (ops-console §4.2, §5): model_name, provider,
 * router_model_id, modalities multi-select, context_window,
 * max_output_tokens. Client-side validation runs first; server errors render
 * inline (message + copyable request_id, plus the offending field when
 * `param` matches). Success navigates to the detail page.
 */
export function NewModelForm() {
  const router = useRouter();
  const { csrfToken } = useOpsSession();
  const [values, setValues] = useState<ModelFormValues>(EMPTY_MODEL_FORM);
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
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      setError({ message: "请修正表单中标红的字段", requestId: null });
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const created = await opsRequestJson<OpsModelItem>("/models", {
        method: "POST",
        csrfToken,
        body: buildModelPayload(values),
      });
      router.push(`/ops/models/${encodeURIComponent(created.id)}`);
      router.refresh();
    } catch (err) {
      if (isApiError(err) && err.status === 401) {
        router.replace("/ops/login");
        router.refresh();
        return;
      }
      const info = opsUserFacingError(err);
      if (isApiError(err) && err.param) {
        const fieldParam = err.param === "pt_multiplier_micro" ? "pt_multiplier" : err.param;
        if (fieldParam !== "modalities") {
          setFieldErrors((prev) => ({ ...prev, [fieldParam]: err.message }));
        }
      }
      setError({ message: info.message, requestId: info.requestId });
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
          placeholder="如 gpt-x"
          description="创建后不可修改，全局唯一。"
          value={values.model_name}
          onValueChange={(value) => setField("model_name", value)}
          error={fieldErrors.model_name}
          isRequired
          isDisabled={submitting}
        />
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField
            label="提供方（provider）"
            name="provider"
            placeholder="如 openai"
            value={values.provider}
            onValueChange={(value) => setField("provider", value)}
            error={fieldErrors.provider}
            isRequired
            isDisabled={submitting}
          />
          <FormField
            label="路由模型 ID（router_model_id）"
            name="router_model_id"
            placeholder="如 openai/gpt-x"
            value={values.router_model_id}
            onValueChange={(value) => setField("router_model_id", value)}
            error={fieldErrors.router_model_id}
            isRequired
            isDisabled={submitting}
          />
        </div>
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
            type="text"
            placeholder="如 128000"
            value={values.context_window}
            onValueChange={(value) => setField("context_window", value)}
            error={fieldErrors.context_window}
            isRequired
            isDisabled={submitting}
          />
          <FormField
            label="输出上限（max_output_tokens）"
            name="max_output_tokens"
            type="text"
            placeholder="如 4096"
            value={values.max_output_tokens}
            onValueChange={(value) => setField("max_output_tokens", value)}
            error={fieldErrors.max_output_tokens}
            isRequired
            isDisabled={submitting}
          />
        </div>
        <FormField
          label="pt 倍率（pt_multiplier_micro）"
          name="pt_multiplier"
          placeholder="如 1.000000"
          description="1.000000 = 原价；0 = 不扣预算（费用由公司承担，不计入个人预算）；最多 6 位小数，非负。"
          value={values.pt_multiplier}
          onValueChange={(value) => setField("pt_multiplier", value)}
          error={fieldErrors.pt_multiplier}
          isDisabled={submitting}
        />
        {error ? <OpsErrorAlert message={error.message} requestId={error.requestId} /> : null}
        <div className="flex items-center gap-2">
          <Button type="submit" isPending={submitting} isDisabled={submitting}>
            {submitting ? "创建中…" : "创建模型"}
          </Button>
          <Button
            type="button"
            variant="tertiary"
            isDisabled={submitting}
            onPress={() => router.push("/ops/models")}
          >
            取消
          </Button>
        </div>
      </form>
    </Card.Content>
  );
}
