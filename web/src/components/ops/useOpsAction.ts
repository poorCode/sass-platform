"use client";

import { useCallback, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { isOpsUnauthenticated, opsUserFacingError } from "@/lib/opsModel";

export type OpsActionError = { message: string; requestId: string | null } | null;

/**
 * Shared write-action state for ops Client Components (ops-console §5):
 * tracks pending (Spinner + disabled), surfaces the error message with the
 * copyable request_id, and redirects to `/ops/login` when the session has
 * expired (401 from a client action).
 */
export function useOpsAction() {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<OpsActionError>(null);
  const running = useRef(false);

  const run = useCallback(
    async (action: () => Promise<void>): Promise<boolean> => {
      if (running.current) return false;
      running.current = true;
      setPending(true);
      setError(null);
      try {
        await action();
        return true;
      } catch (err) {
        if (isOpsUnauthenticated(err)) {
          router.replace("/ops/login");
          router.refresh();
          return false;
        }
        const info = opsUserFacingError(err);
        setError({ message: info.message, requestId: info.requestId });
        return false;
      } finally {
        running.current = false;
        setPending(false);
      }
    },
    [router],
  );

  return { pending, error, setError, run };
}
