/**
 * Pure ops console helpers shared by Server Components, Client Components and
 * Vitest (docs/architecture/ops-console.md §5, §4.2): response types, status
 * labels/tones, the model lifecycle transition table, form validation and the
 * ops error-copy mapping. No React/Next imports.
 */
import { ApiError, isApiError, type ErrorEnvelope } from "./errors";
import { formatMoney, formatMultiplier } from "./format";

export type { ErrorEnvelope };
export { ApiError, isApiError };

export type OpsUser = { id: string; email: string };
export type OpsSessionResponse = { user: OpsUser; csrf_token: string };

export type ModelStatus = "active" | "disabled" | "deprecated" | "retired";

export const MODEL_STATUSES: readonly ModelStatus[] = [
  "active",
  "disabled",
  "deprecated",
  "retired",
];

export const MODEL_STATUS_LABELS: Record<ModelStatus, string> = {
  active: "可用",
  disabled: "已停用",
  deprecated: "已弃用",
  retired: "已退役",
};

export type StatusTone = "default" | "accent" | "success" | "warning" | "danger";

export const MODEL_STATUS_TONES: Record<ModelStatus, StatusTone> = {
  active: "success",
  disabled: "default",
  deprecated: "warning",
  retired: "danger",
};

export type OpsModelPrice = {
  id: string;
  input_price: number;
  output_price: number;
  cache_read_price: number | null;
  cache_write_price: number | null;
  reasoning_price: number | null;
  effective_from: string;
  effective_to: string | null;
};

export type OpsModelItem = {
  id: string;
  model_name: string;
  provider: string;
  router_model_id: string;
  modalities: string[];
  context_window: number;
  max_output_tokens: number;
  status: ModelStatus;
  deprecated_at: string | null;
  /** pt 倍率 in integer micro-units (1_000_000 = 1.000000; 0 = 不扣预算). */
  pt_multiplier_micro: number;
  version: number;
  created_at: string;
  updated_at: string;
  current_price?: OpsModelPrice | null;
  prices?: OpsModelPrice[];
};

export type OpsModelListResponse = {
  items: OpsModelItem[];
  next_cursor: string | null;
};

export type OpsModelPricesResponse = {
  items: OpsModelPrice[];
  next_cursor: string | null;
};

export type OpsOrgItem = {
  id: string;
  name: string;
  status: string;
  created_at: string;
  member_count: number;
  project_count: number;
};

export type OpsOrgListResponse = {
  items: OpsOrgItem[];
  next_cursor: string | null;
};

export type OpsOrgCreatedResponse = {
  org: OpsOrgItem;
  invite_link: string;
  token: string;
};

export type OpsOrgProjectItem = {
  id: string;
  name: string;
  status: string;
  created_at: string;
};

export type OpsOrgProjectsResponse = {
  items: OpsOrgProjectItem[];
  next_cursor: string | null;
};

export type OpsQuotaResponse = {
  rpm: number;
  tpm: number;
  concurrency: number;
  monthly_token_quota: number;
  project_version: number;
  peak_requests_30d: number;
  peak_tokens_30d: number;
};

export type OpsUserOrgSummary = {
  org_id: string;
  org_name: string;
  role: string;
  status: string;
};

export type OpsUserItem = {
  user_id: string;
  email: string;
  status: string;
  last_login_at: string | null;
  orgs: OpsUserOrgSummary[];
};

export type OpsResetPasswordResponse = {
  reset_link: string;
  token: string;
};

// ---------------------------------------------------------------------------
// Status labels (ops-facing Chinese copy)
// ---------------------------------------------------------------------------

export const ORG_STATUS_LABELS: Record<string, string> = {
  active: "正常",
  suspended: "已挂起",
  deleted: "已删除",
};

export const ORG_STATUS_TONES: Record<string, StatusTone> = {
  active: "success",
  suspended: "warning",
  deleted: "danger",
};

export const USER_STATUS_LABELS: Record<string, string> = {
  active: "正常",
  disabled: "已停用",
};

export const USER_STATUS_TONES: Record<string, StatusTone> = {
  active: "success",
  disabled: "danger",
};

export const PROJECT_STATUS_LABELS: Record<string, string> = {
  active: "活跃",
  archived: "已归档",
};

export function modelStatusLabel(status: string): string {
  return MODEL_STATUS_LABELS[status as ModelStatus] ?? status;
}

export function modelStatusTone(status: string): StatusTone {
  return MODEL_STATUS_TONES[status as ModelStatus] ?? "default";
}

export function orgStatusLabel(status: string): string {
  return ORG_STATUS_LABELS[status] ?? status;
}

export function orgStatusTone(status: string): StatusTone {
  return ORG_STATUS_TONES[status] ?? "default";
}

export function userStatusLabel(status: string): string {
  return USER_STATUS_LABELS[status] ?? status;
}

export function userStatusTone(status: string): StatusTone {
  return USER_STATUS_TONES[status] ?? "default";
}

export function projectStatusLabel(status: string): string {
  return PROJECT_STATUS_LABELS[status] ?? status;
}

// ---------------------------------------------------------------------------
// Model lifecycle state machine (ops-console §4.5, model-catalog §5)
// active ↔ disabled, active → deprecated, deprecated → active | retired,
// retired terminal.
// ---------------------------------------------------------------------------

export type ModelTransition = {
  to: ModelStatus;
  label: string;
  /** Requires a confirmation dialog before submitting. */
  confirm: boolean;
  /** Destructive/high-risk styling and AlertDialog status. */
  danger: boolean;
};

const TRANSITIONS: Record<ModelStatus, readonly ModelTransition[]> = {
  active: [
    { to: "disabled", label: "停用", confirm: false, danger: false },
    { to: "deprecated", label: "标记弃用", confirm: true, danger: false },
  ],
  disabled: [{ to: "active", label: "启用", confirm: false, danger: false }],
  deprecated: [
    { to: "active", label: "恢复为可用", confirm: false, danger: false },
    { to: "retired", label: "退役", confirm: true, danger: true },
  ],
  retired: [],
};

/** Legal next states for the given model status (empty for retired). */
export function modelTransitions(status: string): readonly ModelTransition[] {
  return TRANSITIONS[status as ModelStatus] ?? [];
}

export type TransitionConfirmCopy = {
  title: string;
  body: string;
};

/** Confirmation dialog copy for a status transition (null when unconfirmed). */
export function transitionConfirmCopy(
  from: string,
  to: ModelStatus,
): TransitionConfirmCopy | null {
  if (from === "active" && to === "deprecated") {
    return {
      title: "确认标记为已弃用？",
      body: "弃用后模型仍可调用，但目录文档会标注弃用日期。退役需在弃用满 30 天公告期后才能执行；恢复为可用会清除弃用时间。",
    };
  }
  if (from === "deprecated" && to === "retired") {
    return {
      title: "确认退役该模型？",
      body: "退役后模型永久下架且不可恢复（终态）。需距弃用时间 deprecated_at 满 30 天公告期，否则将被服务端拒绝（无法绕过，紧急下架请使用停用）。",
    };
  }
  return null;
}

// ---------------------------------------------------------------------------
// Price / quota display helpers
// ---------------------------------------------------------------------------

/** One-line summary of the currently effective price (list table cell). */
export function priceSummary(price: OpsModelPrice | null | undefined): string {
  if (!price) return "暂无生效价格";
  return `输入 ${formatMoney(price.input_price)} / 输出 ${formatMoney(price.output_price)} / 1M tokens`;
}

/** Optional price component display (em dash when null). */
export function optionalPriceText(value: number | null | undefined): string {
  if (value === null || value === undefined) return "—";
  return formatMoney(value);
}

/** Quota summary shown in the org project list. */
export function quotaSummary(quota: OpsQuotaResponse): string {
  return `RPM ${quota.rpm} · TPM ${quota.tpm} · 并发 ${quota.concurrency} · 月额度 ${quota.monthly_token_quota}`;
}

// ---------------------------------------------------------------------------
// Modalities
// ---------------------------------------------------------------------------

export type ModalityOption = { value: string; label: string };

export const MODALITY_OPTIONS: readonly ModalityOption[] = [
  { value: "text", label: "文本 (text)" },
  { value: "image", label: "图像 (image)" },
  { value: "audio", label: "音频 (audio)" },
  { value: "embeddings", label: "向量 (embeddings)" },
];

export function modalityLabel(value: string): string {
  return MODALITY_OPTIONS.find((option) => option.value === value)?.value ?? value;
}

// ---------------------------------------------------------------------------
// Form parsing & validation
// ---------------------------------------------------------------------------

/** Parses a decimal positive integer string (no sign/whitespace tricks). */
export function parsePositiveInt(raw: string): number | null {
  const t = raw.trim();
  if (!/^\d+$/.test(t)) return null;
  const n = Number(t);
  return Number.isSafeInteger(n) && n > 0 ? n : null;
}

/** Parses a decimal non-negative integer string. */
export function parseNonNegativeInt(raw: string): number | null {
  const t = raw.trim();
  if (!/^\d+$/.test(t)) return null;
  const n = Number(t);
  return Number.isSafeInteger(n) && n >= 0 ? n : null;
}

/** Maximum pt multiplier accepted by the ops form: 1000 (1_000_000_000 micro). */
export const MAX_MULTIPLIER_MICRO = 1_000_000_000;

/** Formats an integer micro-unit multiplier as a 6-decimal number (0 → 0.000000). */
export function formatModelMultiplier(multiplierMicro: number | null | undefined): string {
  return formatMultiplier(multiplierMicro);
}

/** Ops-facing one-line explanation of a pt multiplier value. */
export function ptMultiplierSummary(multiplierMicro: number): string {
  if (multiplierMicro === 0) return "不扣预算（0，费用由公司承担）";
  if (multiplierMicro === 1_000_000) return `${formatMultiplier(multiplierMicro)}（原价）`;
  return `${formatMultiplier(multiplierMicro)}（折后价）`;
}

/**
 * Parses a decimal pt multiplier (non-negative, up to 6 decimal places,
 * up to 1000) into integer micro-units (1.000000 → 1_000_000). Returns null
 * for invalid input.
 */
export function parseMultiplierMicro(raw: string): number | null {
  const t = raw.trim();
  const m = /^(\d+)(?:\.(\d{1,6}))?$/.exec(t);
  if (!m) return null;
  const whole = Number(m[1]);
  const frac = Number((m[2] ?? "").padEnd(6, "0"));
  if (!Number.isSafeInteger(whole)) return null;
  const micro = whole * 1_000_000 + frac;
  if (!Number.isSafeInteger(micro) || micro < 0 || micro > MAX_MULTIPLIER_MICRO) return null;
  return micro;
}

export type ModelFormValues = {
  model_name: string;
  provider: string;
  router_model_id: string;
  modalities: string[];
  context_window: string;
  max_output_tokens: string;
  pt_multiplier: string;
};

export type ModelFormPayload = {
  model_name: string;
  provider: string;
  router_model_id: string;
  modalities: string[];
  context_window: number;
  max_output_tokens: number;
  pt_multiplier_micro: number;
};

export const EMPTY_MODEL_FORM: ModelFormValues = {
  model_name: "",
  provider: "",
  router_model_id: "",
  modalities: ["text"],
  context_window: "",
  max_output_tokens: "",
  pt_multiplier: "1.000000",
};

/** Seeds the edit form from an existing model (multiplier as a 6-decimal string). */
export function modelFormFromModel(model: OpsModelItem): ModelFormValues {
  return {
    model_name: model.model_name,
    provider: model.provider,
    router_model_id: model.router_model_id,
    modalities: model.modalities ?? [],
    context_window: String(model.context_window),
    max_output_tokens: String(model.max_output_tokens),
    pt_multiplier: formatMultiplier(model.pt_multiplier_micro),
  };
}

/** Validates the create/edit model form; returns param → Chinese message. */
export function validateModelForm(values: ModelFormValues): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!values.model_name.trim()) errors.model_name = "请输入模型名称";
  if (!values.provider.trim()) errors.provider = "请输入提供方";
  if (!values.router_model_id.trim()) errors.router_model_id = "请输入路由模型 ID";
  if (values.modalities.length === 0) errors.modalities = "请至少选择一种模态";
  if (parsePositiveInt(values.context_window) === null) {
    errors.context_window = "上下文窗口必须为正整数";
  }
  if (parsePositiveInt(values.max_output_tokens) === null) {
    errors.max_output_tokens = "输出上限必须为正整数";
  }
  if (parseMultiplierMicro(values.pt_multiplier) === null) {
    errors.pt_multiplier = "pt 倍率需为 0 到 1000 之间、最多 6 位小数的非负数";
  }
  return errors;
}

/** Builds the POST /models or PATCH /models/:id payload from form values. */
export function buildModelPayload(values: ModelFormValues): ModelFormPayload {
  return {
    model_name: values.model_name.trim(),
    provider: values.provider.trim(),
    router_model_id: values.router_model_id.trim(),
    modalities: values.modalities,
    context_window: Number(values.context_window.trim()),
    max_output_tokens: Number(values.max_output_tokens.trim()),
    pt_multiplier_micro: parseMultiplierMicro(values.pt_multiplier) ?? 1_000_000,
  };
}

/** Builds the PATCH payload (no model_name — immutable; version added). */
export function buildModelPatchPayload(
  values: ModelFormValues,
  version: number,
): Omit<ModelFormPayload, "model_name"> & { version: number } {
  const payload = buildModelPayload(values);
  return {
    provider: payload.provider,
    router_model_id: payload.router_model_id,
    modalities: payload.modalities,
    context_window: payload.context_window,
    max_output_tokens: payload.max_output_tokens,
    pt_multiplier_micro: payload.pt_multiplier_micro,
    version,
  };
}

const RFC3339_RE =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

/** Whether a string is an RFC 3339 timestamp with an explicit zone. */
export function isValidRfc3339(value: string): boolean {
  const trimmed = value.trim();
  if (!RFC3339_RE.test(trimmed)) return false;
  return !Number.isNaN(Date.parse(trimmed));
}

export type PriceFormValues = {
  effective_from: string;
  input_price: string;
  output_price: string;
  cache_read_price: string;
  cache_write_price: string;
  reasoning_price: string;
};

export type PriceFormPayload = {
  effective_from: string;
  input_price: number;
  output_price: number;
  cache_read_price?: number;
  cache_write_price?: number;
  reasoning_price?: number;
};

export const EMPTY_PRICE_FORM: PriceFormValues = {
  effective_from: "",
  input_price: "",
  output_price: "",
  cache_read_price: "",
  cache_write_price: "",
  reasoning_price: "",
};

/** Validates the add-price-version form; returns param → Chinese message. */
export function validatePriceForm(values: PriceFormValues): Record<string, string> {
  const errors: Record<string, string> = {};
  if (!isValidRfc3339(values.effective_from)) {
    errors.effective_from = "生效时间需为带时区的 ISO 8601 时间（如 2026-03-01T00:00:00Z）";
  }
  if (parseNonNegativeInt(values.input_price) === null) {
    errors.input_price = "输入单价必须为非负整数（微单位）";
  }
  if (parseNonNegativeInt(values.output_price) === null) {
    errors.output_price = "输出单价必须为非负整数（微单位）";
  }
  for (const [key, label] of [
    ["cache_read_price", "缓存读取单价"],
    ["cache_write_price", "缓存写入单价"],
    ["reasoning_price", "推理单价"],
  ] as const) {
    const raw = values[key].trim();
    if (raw !== "" && parseNonNegativeInt(raw) === null) {
      errors[key] = `${label}必须为非负整数（微单位），或留空`;
    }
  }
  return errors;
}

/** Builds the POST /models/:id/prices payload; blank optional fields omitted. */
export function buildPricePayload(values: PriceFormValues): PriceFormPayload {
  const payload: PriceFormPayload = {
    effective_from: values.effective_from.trim(),
    input_price: Number(values.input_price.trim()),
    output_price: Number(values.output_price.trim()),
  };
  const optional = [
    ["cache_read_price", values.cache_read_price],
    ["cache_write_price", values.cache_write_price],
    ["reasoning_price", values.reasoning_price],
  ] as const;
  for (const [key, raw] of optional) {
    if (raw.trim() !== "") {
      payload[key] = Number(raw.trim());
    }
  }
  return payload;
}

export type QuotaFormValues = {
  rpm: string;
  tpm: string;
  concurrency: string;
  monthly_token_quota: string;
};

export type QuotaFormPayload = {
  rpm: number;
  tpm: number;
  concurrency: number;
  monthly_token_quota: number;
  project_version: number;
};

export function quotaFormFromResponse(quota: OpsQuotaResponse): QuotaFormValues {
  return {
    rpm: String(quota.rpm),
    tpm: String(quota.tpm),
    concurrency: String(quota.concurrency),
    monthly_token_quota: String(quota.monthly_token_quota),
  };
}

/** Validates the 4-dimension quota edit form. */
export function validateQuotaForm(values: QuotaFormValues): Record<string, string> {
  const errors: Record<string, string> = {};
  if (parsePositiveInt(values.rpm) === null) errors.rpm = "RPM 必须为正整数";
  if (parsePositiveInt(values.tpm) === null) errors.tpm = "TPM 必须为正整数";
  if (parsePositiveInt(values.concurrency) === null) errors.concurrency = "并发数必须为正整数";
  if (parseNonNegativeInt(values.monthly_token_quota) === null) {
    errors.monthly_token_quota = "月度 token 额度必须为非负整数";
  }
  return errors;
}

export function buildQuotaPayload(
  values: QuotaFormValues,
  projectVersion: number,
): QuotaFormPayload {
  return {
    rpm: Number(values.rpm.trim()),
    tpm: Number(values.tpm.trim()),
    concurrency: Number(values.concurrency.trim()),
    monthly_token_quota: Number(values.monthly_token_quota.trim()),
    project_version: projectVersion,
  };
}

// ---------------------------------------------------------------------------
// Error copy (ops-specific codes on top of the shared envelope)
// ---------------------------------------------------------------------------

export type OpsFacingError = {
  message: string;
  code: string | null;
  requestId: string | null;
};

const OPS_CODE_COPY: Record<string, string> = {
  invalid_credentials: "邮箱或密码错误",
  too_many_attempts: "尝试次数过多，请稍后再试",
  unauthenticated: "登录已过期，请重新登录",
  csrf_failed: "请求校验失败，请刷新页面后重试",
  not_found: "未找到对应记录",
  internal_error: "服务暂时不可用，请稍后重试",
};

/**
 * Maps any thrown error to the ops UI copy. Codes with a fixed presentation
 * rule use Chinese copy; other server errors (validation_failed, conflict,
 * retire_too_early, invalid_state_transition, ...) surface `error.message`
 * (ops-console §5) alongside the copyable `request_id`.
 */
export function opsUserFacingError(error: unknown): OpsFacingError {
  if (isApiError(error)) {
    const code = error.code;
    return {
      message: OPS_CODE_COPY[code] ?? error.message,
      code,
      requestId: error.requestId,
    };
  }
  if (error instanceof TypeError) {
    return { message: "网络异常，请检查网络连接后重试", code: null, requestId: null };
  }
  return { message: "发生未知错误，请稍后重试", code: null, requestId: null };
}

/** Whether an error is a 401 from the ops API (redirect to /ops/login). */
export function isOpsUnauthenticated(error: unknown): boolean {
  return isApiError(error) && error.status === 401;
}

/** Whether an error is a CSRF failure (403 csrf_failed). */
export function isOpsCsrfFailure(error: unknown): boolean {
  return isApiError(error) && error.code === "csrf_failed";
}
