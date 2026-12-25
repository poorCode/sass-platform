"use client";

import { createContext, use, useCallback, useMemo, type ReactNode } from "react";
import { useRouter } from "next/navigation";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import type { OpsSessionResponse } from "@/lib/opsModel";

/**
 * Session context for `(ops)` Client Components (ops-console §5): carries the
 * ops user and CSRF token (sent as `X-CSRF-Token` on writes) plus logout.
 * The server `(ops)` console layout reads `GET /ops/api/session` and renders
 * this provider; Client Components never fetch the session themselves.
 */

export type OpsSessionContextValue = {
  session: OpsSessionResponse;
  csrfToken: string;
  /** POST /ops/api/auth/logout with CSRF, then lands on /ops/login. */
  logout: () => Promise<void>;
};

const OpsSessionContext = createContext<OpsSessionContextValue | null>(null);

export function OpsSessionProvider({
  session,
  children,
}: {
  session: OpsSessionResponse;
  children: ReactNode;
}) {
  const router = useRouter();

  const logout = useCallback(async () => {
    try {
      await opsRequestJson("/auth/logout", {
        method: "POST",
        csrfToken: session.csrf_token,
      });
    } catch (error) {
      // An already-expired session is effectively logged out.
      if (!isApiError(error) || error.status !== 401) {
        throw error;
      }
    }
    router.replace("/ops/login");
    router.refresh();
  }, [router, session.csrf_token]);

  const value = useMemo<OpsSessionContextValue>(
    () => ({ session, csrfToken: session.csrf_token, logout }),
    [logout, session],
  );

  return <OpsSessionContext value={value}>{children}</OpsSessionContext>;
}

/** Returns the ops session context; throws outside the `(ops)` console layout. */
export function useOpsSession(): OpsSessionContextValue {
  const value = use(OpsSessionContext);
  if (!value) {
    throw new Error("useOpsSession must be used within an OpsSessionProvider");
  }
  return value;
}
