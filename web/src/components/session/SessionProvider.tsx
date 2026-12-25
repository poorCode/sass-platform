"use client";

import { createContext, use, useCallback, useMemo, useState, type ReactNode } from "react";
import { useRouter } from "next/navigation";
import { isApiError, requestJson } from "@/lib/api";
import { userFacingError } from "@/lib/errors";
import type { SessionResponse } from "@/lib/sessionModel";

/**
 * Session context for Client Components (docs/architecture/console-ia.md §4,
 * §6): carries the CSRF token (sent as `X-CSRF-Token` on writes), the current
 * user/org/role and the org list (for the org switcher), plus the logout and
 * switch-org actions. The server `(app)` layout reads `GET /session` and
 * renders this provider; Client Components never fetch the session themselves.
 */

export type SessionContextValue = {
  session: SessionResponse;
  csrfToken: string;
  /** Calls `POST /console/api/auth/logout` with the CSRF token, then lands on `/login`. */
  logout: () => Promise<void>;
  /** Calls `POST /console/api/session/org` with the CSRF token, then returns to `/`. */
  switchOrg: (orgId: string) => Promise<void>;
};

const SessionContext = createContext<SessionContextValue | null>(null);

export function SessionProvider({
  session,
  children,
}: {
  session: SessionResponse;
  children: ReactNode;
}) {
  const router = useRouter();
  const [current, setCurrent] = useState<SessionResponse>(session);

  const logout = useCallback(async () => {
    try {
      await requestJson("/auth/logout", {
        method: "POST",
        csrfToken: current.csrf_token,
      });
    } catch (error) {
      // An already-expired session is effectively logged out; any other
      // error is surfaced by navigating to /login anyway.
      if (!isApiError(error) || error.status !== 401) {
        throw error;
      }
    }
    router.replace("/login");
    router.refresh();
  }, [current.csrf_token, router]);

  const switchOrg = useCallback(
    async (orgId: string) => {
      const result = await requestJson<{ current_org_id: string; role: string }>("/session/org", {
        method: "POST",
        csrfToken: current.csrf_token,
        body: { org_id: orgId },
      });
      const target = current.orgs.find((org) => org.id === orgId);
      setCurrent((prev) => ({
        ...prev,
        role: result.role,
        current_org: {
          ...prev.current_org,
          id: result.current_org_id,
          name: target?.name ?? prev.current_org.name,
        },
      }));
      router.push("/");
      router.refresh();
    },
    [current.csrf_token, current.orgs, router],
  );

  const value = useMemo<SessionContextValue>(
    () => ({ session: current, csrfToken: current.csrf_token, logout, switchOrg }),
    [current, logout, switchOrg],
  );

  return <SessionContext value={value}>{children}</SessionContext>;
}

/** Returns the session context; throws when used outside the `(app)` shell. */
export function useSession(): SessionContextValue {
  const value = use(SessionContext);
  if (!value) {
    throw new Error("useSession must be used within a SessionProvider");
  }
  return value;
}

/** Convenience helper to turn any thrown error into a Chinese toast message. */
export function describeActionError(error: unknown): string {
  const { message, requestId } = userFacingError(error);
  return requestId ? `${message}（request_id: ${requestId}）` : message;
}
