import { describe, expect, it } from "vitest";
import {
  firstFailure,
  isForbiddenFailure,
  toPageFailure,
  type PageResult,
} from "./pageResult";
import { ApiError } from "./errors";

const err = (status: number, code: string, message = "m", requestId: string | null = "req_1") =>
  new ApiError(status, { message, type: "t", param: null, code, request_id: requestId });

describe("toPageFailure", () => {
  it("maps a 403 to the forbidden failure with the user-facing message", () => {
    const failure = toPageFailure(err(403, "organization_suspended", "raw"));
    expect(failure).toEqual({
      ok: false,
      kind: "forbidden",
      status: 403,
      message: "当前组织已被挂起，请联系管理员",
      requestId: "req_1",
    });
    expect(isForbiddenFailure(failure)).toBe(true);
  });

  it("maps any other error to an inline error failure", () => {
    const failure = toPageFailure(err(500, "internal_error", "boom", "req_2"));
    expect(failure.kind).toBe("error");
    expect(failure.status).toBe(500);
    // Unmapped codes surface the server message (userFacingError).
    expect(failure.message).toBe("boom");
    expect(failure.requestId).toBe("req_2");
    expect(isForbiddenFailure(failure)).toBe(false);
    // A non-API error (network) has status 0 and no request id.
    expect(toPageFailure(new TypeError("fetch failed"))).toEqual({
      ok: false,
      kind: "error",
      status: 0,
      message: "网络异常，请检查网络连接后重试",
      requestId: null,
    });
  });
});

describe("firstFailure", () => {
  const ok = <T,>(data: T): PageResult<T> => ({ ok: true, data });

  it("returns null when every fetch succeeded", () => {
    expect(firstFailure([ok(1), ok("x"), ok(null)])).toBeNull();
    expect(firstFailure([])).toBeNull();
  });

  it("returns the first failed result of the parallel fetches", () => {
    const first = toPageFailure(err(500, "internal_error", "a", "req_a"));
    const second = toPageFailure(err(403, "forbidden", "b", "req_b"));
    expect(firstFailure([ok(1), first, second])).toBe(first);
    expect(firstFailure([ok(1), second])).toBe(second);
  });
});
