"use client";

import { useCallback, useRef, useState } from "react";
import { useRouter } from "next/navigation";
import { consoleActionError, isUnauthorized, type ConsoleActionError } from "@/lib/consoleModel";

/**
 * Shared write-action state for console Client Components (console-ia §7):
 * tracks pending (Spinner + disabled), surfaces the error message with the
 * copyable request_id, and redirects to `/login` when the session has
 * expired (401 from a client action).
 */
export function useConsoleAction() {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<ConsoleActionError | null>(null);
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
        if (isUnauthorized(err)) {
          router.replace("/login");
          router.refresh();
          return false;
        }
        setError(consoleActionError(err));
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
