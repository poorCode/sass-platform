import { describe, expect, it } from "vitest";
import {
  ApiError,
  errorEnvelopeFromBody,
  isApiError,
  parseErrorEnvelope,
  retryAfterSeconds,
  userFacingError,
} from "./errors";

describe("parseErrorEnvelope", () => {
  it("parses the standard error envelope", () => {
    const envelope = parseErrorEnvelope({
      error: {
        message: "Invalid email or password.",
        type: "authentication_error",
        param: null,
        code: "invalid_credentials",
        request_id: "req_01ABC",
      },
    });
    expect(envelope).toEqual({
      message: "Invalid email or password.",
      type: "authentication_error",
      param: null,
      code: "invalid_credentials",
      request_id: "req_01ABC",
    });
  });

  it("keeps param and request_id when present", () => {
    const envelope = parseErrorEnvelope({
      error: {
        message: "password is required",
        type: "invalid_request_error",
        param: "password",
        code: "validation_failed",
        request_id: "req_02",
      },
    });
    expect(envelope?.param).toBe("password");
    expect(envelope?.request_id).toBe("req_02");
  });

  it("returns null for non-envelope payloads", () => {
    expect(parseErrorEnvelope(null)).toBeNull();
    expect(parseErrorEnvelope("plain text")).toBeNull();
    expect(parseErrorEnvelope({})).toBeNull();
    expect(parseErrorEnvelope({ error: "not an object" })).toBeNull();
    expect(parseErrorEnvelope({ error: { code: "unauthenticated" } })).toBeNull();
  });

  it("tolerates missing optional fields and non-string request_id/param", () => {
    const envelope = parseErrorEnvelope({
      error: { message: "Not found.", code: "not_found", type: "not_found_error" },
    });
    expect(envelope).toEqual({
      message: "Not found.",
      type: "not_found_error",
      param: null,
      code: "not_found",
      request_id: null,
    });
    expect(
      parseErrorEnvelope({ error: { message: "m", code: "c", type: "t", param: 3, request_id: 7 } }),
    ).toMatchObject({ param: null, request_id: null });
  });
});

describe("errorEnvelopeFromBody", () => {
  it("parses a JSON string body", () => {
    const body = JSON.stringify({
      error: { message: "m", type: "t", param: null, code: "c", request_id: "req_1" },
    });
    expect(errorEnvelopeFromBody(body)?.code).toBe("c");
  });

  it("returns null for invalid or empty bodies", () => {
    expect(errorEnvelopeFromBody("")).toBeNull();
    expect(errorEnvelopeFromBody("<html>")).toBeNull();
    expect(errorEnvelopeFromBody(undefined)).toBeNull();
  });
});

describe("retryAfterSeconds", () => {
  it("reads a positive integer Retry-After header", () => {
    expect(retryAfterSeconds("12")).toBe(12);
    expect(retryAfterSeconds(" 1 ")).toBe(1);
  });

  it("returns null for missing, zero, negative or non-numeric values", () => {
    expect(retryAfterSeconds(null)).toBeNull();
    expect(retryAfterSeconds(undefined)).toBeNull();
    expect(retryAfterSeconds("0")).toBeNull();
    expect(retryAfterSeconds("-3")).toBeNull();
    expect(retryAfterSeconds("soon")).toBeNull();
    expect(retryAfterSeconds("2.5")).toBeNull();
  });
});

describe("ApiError / isApiError", () => {
  it("builds an ApiError from an envelope and status", () => {
    const err = new ApiError(401, {
      message: "Invalid email or password.",
      type: "authentication_error",
      param: null,
      code: "invalid_credentials",
      request_id: "req_9",
    });
    expect(isApiError(err)).toBe(true);
    expect(err.status).toBe(401);
    expect(err.code).toBe("invalid_credentials");
    expect(err.message).toBe("Invalid email or password.");
    expect(err.requestId).toBe("req_9");
    expect(err.type).toBe("authentication_error");
    expect(err.param).toBeNull();
  });

  it("distinguishes non-ApiError values", () => {
    expect(isApiError(new Error("x"))).toBe(false);
    expect(isApiError(null)).toBe(false);
    expect(isApiError({ status: 401, code: "x" })).toBe(false);
  });
});

describe("userFacingError", () => {
  it("maps known codes to Chinese copy and prefers the server message otherwise", () => {
    const cases: [number, string, string, string | null][] = [
      [401, "invalid_credentials", "Invalid email or password.", "邮箱或密码错误"],
      [429, "too_many_attempts", "Too many failed attempts.", "尝试次数过多，请稍后再试"],
      [403, "organization_suspended", "Org suspended.", "当前组织已被挂起，请联系管理员"],
      [401, "unauthenticated", "Not authenticated.", "登录已过期，请重新登录"],
      [409, "invite_expired", "The invitation has expired.", "该邀请已过期或已被撤销"],
      [400, "invalid_request", "The reset token is invalid or has expired.", "链接无效或已过期"],
      [403, "forbidden", "No permission.", "没有权限执行此操作"],
      [403, "csrf_failed", "CSRF failed.", "请求校验失败，请刷新页面后重试"],
    ];
    for (const [status, code, serverMessage, want] of cases) {
      const err = new ApiError(status, {
        message: serverMessage,
        type: "x",
        param: null,
        code,
        request_id: "req_1",
      });
      expect(userFacingError(err).message, code).toBe(want);
    }

    const generic = new ApiError(409, {
      message: "A conflicting resource already exists.",
      type: "invalid_request_error",
      param: null,
      code: "conflict",
      request_id: "req_2",
    });
    expect(userFacingError(generic).message).toBe("A conflicting resource already exists.");
    expect(userFacingError(generic).requestId).toBe("req_2");
  });

  it("handles network failures and unknown errors", () => {
    expect(userFacingError(new TypeError("Failed to fetch")).message).toBe(
      "网络异常，请检查网络连接后重试",
    );
    expect(userFacingError(new Error("boom"))).toEqual({
      message: "发生未知错误，请稍后重试",
      code: null,
      requestId: null,
    });
    expect(userFacingError("oops").code).toBeNull();
  });
});
