/**
 * Write-action policy shared by the console and ops write-action hooks
 * (console-ia §7, ops-console §5): one shape for an action error, one rule for
 * a session-expired 401, and one mapping from a thrown request error to the
 * error-card copy (the console and ops code tables differ). No React or
 * Next.js imports so Vitest covers it directly (T-WEB-01).
 */
import { isApiError } from "./errors";
import { consoleActionError } from "./consoleModel";
import { opsUserFacingError } from "./opsModel";

/**
 * A failed write action, ready for an inline error card and for callers that
 * need the server parameter/status (field errors, optimistic-lock refreshes).
 */
export type ActionError = {
  message: string;
  requestId: string | null;
  code: string | null;
  param: string | null;
  status: number | null;
};

/** Maps a thrown error to user-facing copy (console vs ops code tables). */
export type ActionErrorCopy = (error: unknown) => {
  message: string;
  requestId: string | null;
};

/** Maps a thrown request error to the unified ActionError shape. */
export function toActionError(error: unknown, mapError: ActionErrorCopy): ActionError {
  const copy = mapError(error);
  return {
    message: copy.message,
    requestId: copy.requestId,
    code: isApiError(error) ? error.code : null,
    param: isApiError(error) ? error.param : null,
    status: isApiError(error) ? error.status : null,
  };
}

/**
 * A 401 that means the session is missing/expired and the user must log in
 * again. A 401 `invalid_credentials` (wrong password on a confirm dialog) is
 * a form error and stays in place.
 */
export function isSessionExpired(error: unknown): boolean {
  return isApiError(error) && error.status === 401 && error.code !== "invalid_credentials";
}

export type WriteActionPolicy = {
  /** Login route for the console (`/login`) or ops (`/ops/login`). */
  redirectTo: string;
  /** Maps a thrown error to user-facing copy (console vs ops code tables). */
  mapError: ActionErrorCopy;
};

export const CONSOLE_WRITE_POLICY: WriteActionPolicy = {
  redirectTo: "/login",
  mapError: consoleActionError,
};

export const OPS_WRITE_POLICY: WriteActionPolicy = {
  redirectTo: "/ops/login",
  mapError: opsUserFacingError,
};
