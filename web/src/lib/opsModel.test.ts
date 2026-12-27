import { describe, expect, it } from "vitest";
import {
  ApiError,
  EMPTY_MODEL_FORM,
  EMPTY_PRICE_FORM,
  buildModelPatchPayload,
  buildModelPayload,
  buildPricePayload,
  buildQuotaPayload,
  formatModelMultiplier,
  isValidRfc3339,
  modelFormFromModel,
  parseMultiplierMicro,
  ptMultiplierSummary,
  isOpsCsrfFailure,
  isOpsUnauthenticated,
  modelStatusLabel,
  modelStatusTone,
  modelTransitions,
  opsUserFacingError,
  optionalPriceText,
  orgStatusLabel,
  parseNonNegativeInt,
  parsePositiveInt,
  priceSummary,
  projectStatusLabel,
  quotaFormFromResponse,
  quotaSummary,
  transitionConfirmCopy,
  userStatusLabel,
  validateModelForm,
  validatePriceForm,
  validateQuotaForm,
} from "./opsModel";

describe("model lifecycle transitions", () => {
  it("returns only legal transitions for each status", () => {
    expect(modelTransitions("active").map((t) => t.to)).toEqual(["disabled", "deprecated"]);
    expect(modelTransitions("disabled").map((t) => t.to)).toEqual(["active"]);
    expect(modelTransitions("deprecated").map((t) => t.to)).toEqual(["active", "retired"]);
    expect(modelTransitions("retired")).toEqual([]);
  });

  it("marks deprecated and retired transitions as confirmed and retired as danger", () => {
    const active = modelTransitions("active");
    expect(active.find((t) => t.to === "disabled")?.confirm).toBe(false);
    const deprecated = active.find((t) => t.to === "deprecated");
    expect(deprecated?.confirm).toBe(true);
    const retired = modelTransitions("deprecated").find((t) => t.to === "retired");
    expect(retired?.confirm).toBe(true);
    expect(retired?.danger).toBe(true);
    expect(transitionConfirmCopy("deprecated", "retired")?.body).toContain("30 天");
    expect(transitionConfirmCopy("deprecated", "retired")?.body).toContain("deprecated_at");
    expect(transitionConfirmCopy("active", "disabled")).toBeNull();
  });

  it("labels and tones statuses in Chinese", () => {
    expect(modelStatusLabel("active")).toBe("可用");
    expect(modelStatusLabel("deprecated")).toBe("已弃用");
    expect(modelStatusLabel("retired")).toBe("已退役");
    expect(modelStatusTone("active")).toBe("success");
    expect(modelStatusTone("unknown")).toBe("default");
    expect(orgStatusLabel("suspended")).toBe("已挂起");
    expect(userStatusLabel("disabled")).toBe("已停用");
    expect(projectStatusLabel("archived")).toBe("已归档");
  });
});

describe("price and quota display", () => {
  it("summarises the effective price from micro-units", () => {
    expect(priceSummary(null)).toBe("暂无生效价格");
    expect(
      priceSummary({
        id: "p1",
        input_price: 1000000,
        output_price: 2000000,
        cache_read_price: null,
        cache_write_price: null,
        reasoning_price: null,
        effective_from: "2026-01-01T00:00:00Z",
        effective_to: null,
      }),
    ).toBe("输入 $1.00 / 输出 $2.00 / 1M tokens");
    expect(optionalPriceText(null)).toBe("—");
    expect(optionalPriceText(250000)).toBe("$0.25");
  });

  it("summarises quota dimensions", () => {
    expect(
      quotaSummary({
        rpm: 600,
        tpm: 200000,
        concurrency: 50,
        monthly_token_quota: 10000000,
        project_version: 1,
        peak_requests_30d: 0,
        peak_tokens_30d: 0,
      }),
    ).toBe("RPM 600 · TPM 200000 · 并发 50 · 月额度 10000000");
  });
});

describe("integer parsing", () => {
  it("accepts positive and non-negative decimal integers only", () => {
    expect(parsePositiveInt("128000")).toBe(128000);
    expect(parsePositiveInt("0")).toBeNull();
    expect(parsePositiveInt("-3")).toBeNull();
    expect(parsePositiveInt("1.5")).toBeNull();
    expect(parsePositiveInt("12abc")).toBeNull();
    expect(parsePositiveInt(" 42 ")).toBe(42);
    expect(parseNonNegativeInt("0")).toBe(0);
    expect(parseNonNegativeInt("-1")).toBeNull();
  });
});

describe("model form validation", () => {
  it("flags every missing/invalid field", () => {
    const errors = validateModelForm({ ...EMPTY_MODEL_FORM, modalities: [] });
    expect(Object.keys(errors).sort()).toEqual([
      "context_window",
      "max_output_tokens",
      "modalities",
      "model_name",
      "provider",
      "router_model_id",
    ]);
  });

  it("accepts a complete form and builds create/patch payloads", () => {
    const values = {
      model_name: " gpt-y ",
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text", "image"],
      context_window: "128000",
      max_output_tokens: "4096",
      pt_multiplier: "1.000000",
    };
    expect(validateModelForm(values)).toEqual({});
    expect(buildModelPayload(values)).toEqual({
      model_name: "gpt-y",
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text", "image"],
      context_window: 128000,
      max_output_tokens: 4096,
      pt_multiplier_micro: 1_000_000,
    });
    expect(buildModelPatchPayload(values, 3)).toEqual({
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text", "image"],
      context_window: 128000,
      max_output_tokens: 4096,
      pt_multiplier_micro: 1_000_000,
      version: 3,
    });
    expect("model_name" in buildModelPatchPayload(values, 3)).toBe(false);
  });
});

describe("price form validation", () => {
  it("requires an RFC 3339 effective_from and non-negative integers", () => {
    expect(isValidRfc3339("2026-03-01T00:00:00Z")).toBe(true);
    expect(isValidRfc3339("2026-03-01T08:00:00+08:00")).toBe(true);
    expect(isValidRfc3339("2026-03-01")).toBe(false);
    expect(isValidRfc3339("not-a-date")).toBe(false);

    const errors = validatePriceForm(EMPTY_PRICE_FORM);
    expect(Object.keys(errors).sort()).toEqual(["effective_from", "input_price", "output_price"]);

    const optionalBad = validatePriceForm({
      ...EMPTY_PRICE_FORM,
      effective_from: "2026-03-01T00:00:00Z",
      input_price: "0",
      output_price: "2000000",
      cache_read_price: "-1",
    });
    expect(Object.keys(optionalBad)).toEqual(["cache_read_price"]);
  });

  it("omits blank optional price components from the payload", () => {
    const payload = buildPricePayload({
      effective_from: " 2026-03-01T00:00:00Z ",
      input_price: "1000000",
      output_price: "2000000",
      cache_read_price: "250000",
      cache_write_price: "",
      reasoning_price: " ",
    });
    expect(payload).toEqual({
      effective_from: "2026-03-01T00:00:00Z",
      input_price: 1000000,
      output_price: 2000000,
      cache_read_price: 250000,
    });
  });
});

describe("quota form validation", () => {
  it("validates the four dimensions and carries project_version", () => {
    const quota = {
      rpm: 600,
      tpm: 200000,
      concurrency: 50,
      monthly_token_quota: 10000000,
      project_version: 7,
      peak_requests_30d: 0,
      peak_tokens_30d: 0,
    };
    const values = quotaFormFromResponse(quota);
    expect(values).toEqual({
      rpm: "600",
      tpm: "200000",
      concurrency: "50",
      monthly_token_quota: "10000000",
    });
    expect(validateQuotaForm(values)).toEqual({});
    expect(buildQuotaPayload(values, 7)).toEqual({
      rpm: 600,
      tpm: 200000,
      concurrency: 50,
      monthly_token_quota: 10000000,
      project_version: 7,
    });
    expect(
      Object.keys(
        validateQuotaForm({
          rpm: "0",
          tpm: "",
          concurrency: "-1",
          monthly_token_quota: "x",
        }),
      ).sort(),
    ).toEqual(["concurrency", "monthly_token_quota", "rpm", "tpm"]);
  });
});

describe("ops error copy", () => {
  const envelope = (code: string, message: string, requestId = "req_1") => ({
    message,
    type: "invalid_request_error",
    param: null,
    code,
    request_id: requestId,
  });

  it("maps fixed codes to Chinese copy and keeps request_id", () => {
    const err = new ApiError(403, envelope("csrf_failed", "CSRF failed"));
    expect(opsUserFacingError(err)).toEqual({
      message: "请求校验失败，请刷新页面后重试",
      code: "csrf_failed",
      requestId: "req_1",
    });
    expect(isOpsCsrfFailure(err)).toBe(true);
    expect(isOpsUnauthenticated(err)).toBe(false);
  });

  it("surfaces the server message for validation/state errors", () => {
    const err = new ApiError(409, envelope("retire_too_early", "retire too early"));
    expect(opsUserFacingError(err)).toEqual({
      message: "retire too early",
      code: "retire_too_early",
      requestId: "req_1",
    });
  });

  it("detects 401 for redirects and handles network errors", () => {
    expect(isOpsUnauthenticated(new ApiError(401, envelope("unauthenticated", "x")))).toBe(true);
    expect(opsUserFacingError(new TypeError("fetch failed"))).toEqual({
      message: "网络异常，请检查网络连接后重试",
      code: null,
      requestId: null,
    });
  });
});

describe("pt multiplier input (ops)", () => {
  it("formats micro-units as a 6-decimal multiplier and marks 0 as 不扣预算", () => {
    expect(formatModelMultiplier(1_000_000)).toBe("1.000000");
    expect(formatModelMultiplier(1_500_000)).toBe("1.500000");
    expect(formatModelMultiplier(0)).toBe("0.000000");
    expect(ptMultiplierSummary(1_000_000)).toBe("1.000000（原价）");
    expect(ptMultiplierSummary(1_500_000)).toBe("1.500000（折后价）");
    expect(ptMultiplierSummary(0)).toBe("不扣预算（0，费用由公司承担）");
  });

  it("parses a decimal multiplier (max 6 decimals, non-negative, bounded) to micro integer", () => {
    expect(parseMultiplierMicro("1")).toBe(1_000_000);
    expect(parseMultiplierMicro("1.5")).toBe(1_500_000);
    expect(parseMultiplierMicro(" 0.375 ")).toBe(375_000);
    expect(parseMultiplierMicro("0")).toBe(0);
    expect(parseMultiplierMicro("1.234567")).toBe(1_234_567);
    expect(parseMultiplierMicro("2.5")).toBe(2_500_000);
    expect(parseMultiplierMicro("1000")).toBe(1_000_000_000);
    expect(parseMultiplierMicro("1000.000001")).toBeNull();
    expect(parseMultiplierMicro("1001")).toBeNull();
    expect(parseMultiplierMicro("-1")).toBeNull();
    expect(parseMultiplierMicro("1.1234567")).toBeNull();
    expect(parseMultiplierMicro("1e3")).toBeNull();
    expect(parseMultiplierMicro("abc")).toBeNull();
    expect(parseMultiplierMicro("")).toBeNull();
    expect(parseMultiplierMicro(".5")).toBeNull();
  });

  it("formats a model into the create/edit form with its current multiplier", () => {
    const values = modelFormFromModel({
      id: "mdl_1",
      model_name: "gpt-x",
      provider: "openai",
      router_model_id: "openai/gpt-x",
      modalities: ["text"],
      context_window: 128000,
      max_output_tokens: 4096,
      status: "active",
      deprecated_at: null,
      pt_multiplier_micro: 1_500_000,
      version: 3,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    });
    expect(values.pt_multiplier).toBe("1.500000");
    expect(values.model_name).toBe("gpt-x");
    expect(values.provider).toBe("openai");
  });

  it("defaults the create form to 1.000000 and validates the multiplier field", () => {
    expect(EMPTY_MODEL_FORM.pt_multiplier).toBe("1.000000");
    const base = {
      model_name: "m",
      provider: "p",
      router_model_id: "r",
      modalities: ["text"],
      context_window: "10",
      max_output_tokens: "10",
      pt_multiplier: "1.000000",
    };
    expect(validateModelForm(base)).toEqual({});
    expect(validateModelForm({ ...base, pt_multiplier: "1.5" })).toEqual({});
    expect(validateModelForm({ ...base, pt_multiplier: "0" })).toEqual({});
    expect(Object.keys(validateModelForm({ ...base, pt_multiplier: "-1" }))).toEqual([
      "pt_multiplier",
    ]);
    expect(Object.keys(validateModelForm({ ...base, pt_multiplier: "" }))).toEqual([
      "pt_multiplier",
    ]);
    expect(Object.keys(validateModelForm({ ...base, pt_multiplier: "1.1234567" }))).toEqual([
      "pt_multiplier",
    ]);
  });

  it("includes pt_multiplier_micro in create and patch payloads", () => {
    const values = {
      model_name: " gpt-y ",
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text"],
      context_window: "128000",
      max_output_tokens: "4096",
      pt_multiplier: "1.25",
    };
    expect(buildModelPayload(values)).toEqual({
      model_name: "gpt-y",
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text"],
      context_window: 128000,
      max_output_tokens: 4096,
      pt_multiplier_micro: 1_250_000,
    });
    expect(buildModelPatchPayload(values, 4)).toEqual({
      provider: "openai",
      router_model_id: "openai/gpt-y",
      modalities: ["text"],
      context_window: 128000,
      max_output_tokens: 4096,
      pt_multiplier_micro: 1_250_000,
      version: 4,
    });
  });
});
