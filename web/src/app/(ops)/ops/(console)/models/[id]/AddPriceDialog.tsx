"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Button } from "@heroui/react";
import { FormField, Modal, Spinner, showSuccessToast } from "@/components/ui";
import { OpsErrorAlert, useOpsSession } from "@/components/ops";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import {
  EMPTY_PRICE_FORM,
  buildPricePayload,
  validatePriceForm,
  type OpsModelPrice,
  type PriceFormValues,
} from "@/lib/opsModel";

/**
 * Add-price-version dialog (ops-console §4.2, §5): `effective_from` plus the
 * price components; explains half-open intervals and append-only versions.
 * Success shows a Toast and refreshes the detail page.
 */
export function AddPriceDialog({
  modelId,
  isOpen,
  onOpenChange,
}: {
  modelId: string;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const router = useRouter();
  const { csrfToken } = useOpsSession();
  const [values, setValues] = useState<PriceFormValues>(EMPTY_PRICE_FORM);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);

  useEffect(() => {
    if (isOpen) {
      setValues(EMPTY_PRICE_FORM);
      setFieldErrors({});
      setError(null);
    }
  }, [isOpen]);

  const setField = <K extends keyof PriceFormValues>(key: K, value: PriceFormValues[K]) => {
    setValues((prev) => ({ ...prev, [key]: value }));
    setFieldErrors((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  };

  const onSubmit = async () => {
    if (submitting) return;
    const errors = validatePriceForm(values);
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      setError({ message: "请修正表单中标红的字段", requestId: null });
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await opsRequestJson<OpsModelPrice>(`/models/${encodeURIComponent(modelId)}/prices`, {
        method: "POST",
        csrfToken,
        body: buildPricePayload(values),
      });
      showSuccessToast("价格版本已新增");
      onOpenChange(false);
      router.refresh();
    } catch (err) {
      if (isApiError(err) && err.status === 401) {
        router.replace("/ops/login");
        router.refresh();
        return;
      }
      if (isApiError(err) && err.param && err.param in values) {
        setFieldErrors((prev) => ({ ...prev, [err.param as string]: err.message }));
      }
      setError({
        message: isApiError(err) ? err.message : "网络异常，请检查网络连接后重试",
        requestId: isApiError(err) ? err.requestId : null,
      });
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      title="新增价格版本"
      description="价格版本只增不改：新版本生效后，半开区间 [effective_from, effective_to) 会按生效时间自动重算相邻版本；effective_from 不能与已有版本重复。"
      className="sm:max-w-[560px]"
      footer={
        <>
          <Button
            slot="close"
            variant="tertiary"
            isDisabled={submitting}
          >
            取消
          </Button>
          <Button isDisabled={submitting} onPress={() => void onSubmit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="提交中" />
                提交中…
              </>
            ) : (
              "新增价格"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4">
        <FormField
          label="生效时间（effective_from，RFC 3339 带时区）"
          name="effective_from"
          placeholder="如 2026-03-01T00:00:00Z"
          description="可填过去（回填）或未来时间；无需填结束时间，由下一版本决定。"
          value={values.effective_from}
          onValueChange={(value) => setField("effective_from", value)}
          error={fieldErrors.effective_from}
          isRequired
          isDisabled={submitting}
        />
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <FormField
            label="输入单价（微单位 / 1M）"
            name="input_price"
            placeholder="如 1000000"
            value={values.input_price}
            onValueChange={(value) => setField("input_price", value)}
            error={fieldErrors.input_price}
            isRequired
            isDisabled={submitting}
          />
          <FormField
            label="输出单价（微单位 / 1M）"
            name="output_price"
            placeholder="如 2000000"
            value={values.output_price}
            onValueChange={(value) => setField("output_price", value)}
            error={fieldErrors.output_price}
            isRequired
            isDisabled={submitting}
          />
          <FormField
            label="缓存读取单价（可选）"
            name="cache_read_price"
            placeholder="留空表示不适用"
            value={values.cache_read_price}
            onValueChange={(value) => setField("cache_read_price", value)}
            error={fieldErrors.cache_read_price}
            isDisabled={submitting}
          />
          <FormField
            label="缓存写入单价（可选）"
            name="cache_write_price"
            placeholder="留空表示不适用"
            value={values.cache_write_price}
            onValueChange={(value) => setField("cache_write_price", value)}
            error={fieldErrors.cache_write_price}
            isDisabled={submitting}
          />
          <FormField
            label="推理单价（可选）"
            name="reasoning_price"
            placeholder="留空表示不适用"
            value={values.reasoning_price}
            onValueChange={(value) => setField("reasoning_price", value)}
            error={fieldErrors.reasoning_price}
            isDisabled={submitting}
          />
        </div>
        {error ? <OpsErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </div>
    </Modal>
  );
}
