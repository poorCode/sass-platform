"use client";

import { useCallback, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { showSuccessToast } from "@/components/ui";
import { requestJson } from "@/lib/api";
import { opsRequestJson } from "@/lib/opsApi";
import { useSession } from "@/components/session/SessionProvider";
import { useOpsSession } from "@/components/ops/OpsSessionProvider";
import {
  CONSOLE_WRITE_POLICY,
  OPS_WRITE_POLICY,
  isSessionExpired,
  toActionError,
  type ActionError,
  type WriteActionPolicy,
} from "@/lib/writeAction";

export type { ActionError };

/** Request init accepted by `request`; the CSRF token is supplied by the hook. */
export type WriteInit = {
  method?: "POST" | "PATCH" | "DELETE" | "PUT";
  body?: unknown;
  headers?: Record<string, string>;
};

export type WriteRequest = <T = unknown>(path: string, init?: WriteInit) => Promise<T>;

export type WriteRunOptions<T> = {
  /** Row/button the action belongs to; surfaced as `pendingKey` / `errorKey`. */
  key?: string;
  /** Toast shown after success. */
  successMessage?: string;
  /** Refresh server data after success (default true; false for navigation). */
  refresh?: boolean;
  /** Called with the result after success, before the toast and refresh. */
  onSuccess?: (data: T) => void;
};

export type WriteOutcome<T> =
  | { ok: true; kind: "ok"; data: T }
  | { ok: false; kind: "busy" }
  | { ok: false; kind: "session_expired" }
  | { ok: false; kind: "error"; error: ActionError };

/**
 * Shared write-action lifecycle for console and ops Client Components
 * (console-ia §7, ops-console §5). One interface hides the CSRF token, the
 * single-flight pending guard, the 401 → login redirect, the error mapping,
 * the success toast and the server-data refresh:
 *
 *   const action = useConsoleAction();
 *   const res = await action.run(
 *     () => action.request("/projects", { method: "POST", body }),
 *     { successMessage: "项目已创建" },
 *   );
 *
 * `pending` / `pendingKey` drive spinners and disabled inputs; `error` /
 * `errorKey` feed the inline error card (keyed when several rows share one
 * hook instance); `run` returns the outcome for callers that need field
 * errors, per-row error state or post-success navigation.
 */
export type WriteAction = {
  pending: boolean;
  /** Key of the in-flight run ("" when started without a key), or null. */
  pendingKey: string | null;
  error: ActionError | null;
  /** Key of the failed run ("" when started without a key), or null. */
  errorKey: string | null;
  clearError: () => void;
  /** Records a client-side validation error in the same error slot as a failed request. */
  reportError: (message: string) => void;
  request: WriteRequest;
  run: <T>(perform: () => Promise<T>, options?: WriteRunOptions<T>) => Promise<WriteOutcome<T>>;
};

type SendFn = <T>(path: string, init: WriteInit) => Promise<T>;

function useWriteAction(policy: WriteActionPolicy, send: SendFn): WriteAction {
  const router = useRouter();
  const [pendingKey, setPendingKey] = useState<string | null>(null);
  const [error, setError] = useState<{ key: string; error: ActionError } | null>(null);
  const running = useRef(false);

  const request = useCallback<WriteRequest>(
    (path, init = {}) => send(path, init),
    [send],
  );

  const run = useCallback(
    async <T,>(perform: () => Promise<T>, options: WriteRunOptions<T> = {}): Promise<WriteOutcome<T>> => {
      if (running.current) return { ok: false, kind: "busy" };
      running.current = true;
      setPendingKey(options.key ?? "");
      setError(null);
      try {
        const data = await perform();
        options.onSuccess?.(data);
        if (options.successMessage) showSuccessToast(options.successMessage);
        if (options.refresh !== false) router.refresh();
        return { ok: true, kind: "ok", data };
      } catch (err) {
        if (isSessionExpired(err)) {
          router.replace(policy.redirectTo);
          router.refresh();
          return { ok: false, kind: "session_expired" };
        }
        const mapped = toActionError(err, policy.mapError);
        setError({ key: options.key ?? "", error: mapped });
        return { ok: false, kind: "error", error: mapped };
      } finally {
        running.current = false;
        setPendingKey(null);
      }
    },
    [policy, router],
  );

  const clearError = useCallback(() => setError(null), []);

  const reportError = useCallback((message: string) => {
    setError({
      key: "",
      error: { message, requestId: null, code: null, param: null, status: null },
    });
  }, []);

  return {
    pending: pendingKey !== null,
    pendingKey,
    error: error?.error ?? null,
    errorKey: error?.key ?? null,
    clearError,
    reportError,
    request,
    run,
  };
}

/** Console write-action hook (`__Host-session` cookie, 401 → `/login`). */
export function useConsoleAction(): WriteAction {
  const { csrfToken } = useSession();
  const send: SendFn = useCallback(
    <T,>(path: string, init: WriteInit) => requestJson<T>(path, { ...init, csrfToken }),
    [csrfToken],
  );
  return useWriteAction(CONSOLE_WRITE_POLICY, send);
}

/** Ops write-action hook (`__Host-ops_session` cookie, 401 → `/ops/login`). */
export function useOpsAction(): WriteAction {
  const { csrfToken } = useOpsSession();
  const send: SendFn = useCallback(
    <T,>(path: string, init: WriteInit) => opsRequestJson<T>(path, { ...init, csrfToken }),
    [csrfToken],
  );
  return useWriteAction(OPS_WRITE_POLICY, send);
}
