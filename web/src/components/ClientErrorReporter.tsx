"use client";

import { useEffect } from "react";
import { buildClientErrorPayload, createErrorDeduper } from "@/lib/clientErrors";

/**
 * Global browser error reporter (docs/operations/observability.md §6):
 * listens for `window.onerror` and `unhandledrejection`, dedupes the same
 * error and POSTs the whitelisted payload to `/console/api/client-errors`.
 * Reporting failures are silent and never affect the page.
 */
export function reportClientError(input: {
  message: string;
  stack?: string | null;
  requestId?: string | null;
}): void {
  if (typeof window === "undefined") return;
  try {
    const payload = buildClientErrorPayload({
      route: window.location.pathname + window.location.search,
      message: input.message,
      stack: input.stack,
      requestId: input.requestId,
      userAgent: navigator.userAgent,
    });
    void fetch("/console/api/client-errors", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(payload),
      keepalive: true,
    }).catch(() => {});
  } catch {
    // Silent: reporting must never break the page.
  }
}

const globalDeduper = createErrorDeduper();

export function ClientErrorReporter() {
  useEffect(() => {
    const onError = (event: ErrorEvent) => {
      const message = event.message || "Unknown error";
      const stack = event.error instanceof Error ? event.error.stack : undefined;
      const route = window.location.pathname + window.location.search;
      if (!globalDeduper.shouldReport(route, message, stack)) return;
      reportClientError({ message, stack });
    };
    const onRejection = (event: PromiseRejectionEvent) => {
      const reason: unknown = event.reason;
      const message =
        reason instanceof Error
          ? reason.message || "Unhandled rejection"
          : typeof reason === "string"
            ? reason
            : "Unhandled rejection";
      const stack = reason instanceof Error ? reason.stack : undefined;
      const route = window.location.pathname + window.location.search;
      if (!globalDeduper.shouldReport(route, message, stack)) return;
      reportClientError({ message, stack });
    };
    window.addEventListener("error", onError);
    window.addEventListener("unhandledrejection", onRejection);
    return () => {
      window.removeEventListener("error", onError);
      window.removeEventListener("unhandledrejection", onRejection);
    };
  }, []);

  return null;
}
