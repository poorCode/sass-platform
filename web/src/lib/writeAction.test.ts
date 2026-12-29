import { describe, expect, it } from "vitest";
import {
  CONSOLE_WRITE_POLICY,
  OPS_WRITE_POLICY,
  isSessionExpired,
  toActionError,
} from "./writeAction";
import { ApiError } from "./errors";

function apiError(status: number, code: string, message = "m", requestId: string | null = "req_1", param: string | null = null) {
  return new ApiError(status, { message, type: "t", param, code, request_id: requestId });
}

describe("isSessionExpired", () => {
  it("treats a 401 as an expired session except invalid_credentials", () => {
    expect(isSessionExpired(apiError(401, "unauthenticated"))).toBe(true);
    expect(isSessionExpired(apiError(401, "invalid_credentials"))).toBe(false);
    expect(isSessionExpired(apiError(403, "forbidden"))).toBe(false);
    expect(isSessionExpired(new TypeError("fetch failed"))).toBe(false);
  });
});

describe("toActionError", () => {
  it("maps console errors with the console copy table and keeps envelope details", () => {
    const info = toActionError(
      apiError(403, "forbidden", "nope", "req_9", "name"),
      CONSOLE_WRITE_POLICY.mapError,
    );
    expect(info).toEqual({
      message: "没有权限执行此操作",
      requestId: "req_9",
      code: "forbidden",
      param: "name",
      status: 403,
    });
  });

  it("maps ops errors with the ops copy table and network errors without envelope details", () => {
    const info = toActionError(apiError(403, "csrf_failed"), OPS_WRITE_POLICY.mapError);
    expect(info).toEqual({
      message: "请求校验失败，请刷新页面后重试",
      requestId: "req_1",
      code: "csrf_failed",
      param: null,
      status: 403,
    });
    const network = toActionError(new TypeError("fetch failed"), OPS_WRITE_POLICY.mapError);
    expect(network).toEqual({
      message: "网络异常，请检查网络连接后重试",
      requestId: null,
      code: null,
      param: null,
      status: null,
    });
  });
});

describe("write action policies", () => {
  it("redirects to the matching login route", () => {
    expect(CONSOLE_WRITE_POLICY.redirectTo).toBe("/login");
    expect(OPS_WRITE_POLICY.redirectTo).toBe("/ops/login");
  });
});
