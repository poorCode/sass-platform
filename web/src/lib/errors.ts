/**
 * Error envelope parsing and user-facing error copy for `/console/api`
 * (docs/api/console-api.md §5, docs/api/v1-contract.md §5.1):
 *
 *   {"error":{"message","type","param","code","request_id"}}
 *
 * Pure module: no React or Next.js imports, so it is unit-tested by Vitest
 * (T-WEB-01) and shared by the server fetch wrapper (`lib/api.ts`) and client
 * components.
 */

export type ErrorEnvelope = {
  message: string;
  type: string;
  param: string | null;
  code: string;
  request_id: string | null;
};

function asRecord(value: unknown): Record<string, unknown> | null {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return null;
  return value as Record<string, unknown>;
}

function stringOrNull(value: unknown): string | null {
  return typeof value === "string" && value !== "" ? value : null;
}

/**
 * Parses an unknown JSON value into an ErrorEnvelope. Returns null when the
 * value is not an error envelope (no `error` object with string `message`,
 * `type` and `code`).
 */
export function parseErrorEnvelope(input: unknown): ErrorEnvelope | null {
  const root = asRecord(input);
  if (!root) return null;
  const error = asRecord(root.error);
  if (!error) return null;
  const { message, type, code } = error;
  if (typeof message !== "string" || typeof type !== "string" || typeof code !== "string") {
    return null;
  }
  return {
    message,
    type,
    param: stringOrNull(error.param),
    code,
    request_id: stringOrNull(error.request_id),
  };
}

/** Parses a raw response body string as an error envelope (null on mismatch). */
export function errorEnvelopeFromBody(body: string | null | undefined): ErrorEnvelope | null {
  if (!body) return null;
  try {
    return parseErrorEnvelope(JSON.parse(body));
  } catch {
    return null;
  }
}

/**
 * Reads the `Retry-After` header as whole seconds (positive integer only).
 * Returns null when absent, zero, negative or not an integer.
 */
export function retryAfterSeconds(header: string | null | undefined): number | null {
  if (header === null || header === undefined) return null;
  const trimmed = header.trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const seconds = Number(trimmed);
  return seconds > 0 ? seconds : null;
}

/** A failed `/console/api` call carrying the parsed envelope and status. */
export class ApiError extends Error {
  readonly status: number;
  readonly envelope: ErrorEnvelope;
  /** `Retry-After` header value in seconds (429 responses), else null. */
  readonly retryAfter: number | null;

  constructor(status: number, envelope: ErrorEnvelope, retryAfter: number | null = null) {
    super(envelope.message);
    this.name = "ApiError";
    this.status = status;
    this.envelope = envelope;
    this.retryAfter = retryAfter;
  }

  get code(): string {
    return this.envelope.code;
  }

  get type(): string {
    return this.envelope.type;
  }

  get param(): string | null {
    return this.envelope.param;
  }

  get requestId(): string | null {
    return this.envelope.request_id;
  }
}

export function isApiError(value: unknown): value is ApiError {
  return value instanceof ApiError;
}

/**
 * Chinese user-facing copy for the console error codes that have a fixed
 * presentation rule (uniform credential error, suspended org, expired
 * invite/reset link, permission/CSRF failures). Other codes use the server
 * message directly (docs/architecture/console-ia.md §4).
 */
const CODE_COPY: Record<string, string> = {
  invalid_credentials: "邮箱或密码错误",
  too_many_attempts: "尝试次数过多，请稍后再试",
  organization_suspended: "当前组织已被挂起，请联系管理员",
  unauthenticated: "登录已过期，请重新登录",
  invite_expired: "该邀请已过期或已被撤销",
  invalid_request: "链接无效或已过期",
  forbidden: "没有权限执行此操作",
  csrf_failed: "请求校验失败，请刷新页面后重试",
  last_owner: "不能降级或移除最后一名所有者",
};

export type UserFacingError = {
  message: string;
  code: string | null;
  requestId: string | null;
};

/** Maps any thrown error to the copy shown to the user plus its request id. */
export function userFacingError(error: unknown): UserFacingError {
  if (isApiError(error)) {
    const code = error.code;
    // A generic 400 invalid_request from the reset flow always means the
    // link is invalid/expired; other invalid_request codes carry their own
    // server message (e.g. malformed JSON).
    if (code === "invalid_request" && error.status === 400) {
      return { message: CODE_COPY.invalid_request, code, requestId: error.requestId };
    }
    return {
      message: CODE_COPY[code] ?? error.message,
      code,
      requestId: error.requestId,
    };
  }
  if (error instanceof TypeError) {
    return { message: "网络异常，请检查网络连接后重试", code: null, requestId: null };
  }
  return { message: "发生未知错误，请稍后重试", code: null, requestId: null };
}
