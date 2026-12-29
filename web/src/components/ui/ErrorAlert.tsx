"use client";

import { Alert } from "@heroui/react";
import { CopyButton } from "./CopyButton";

/**
 * Inline error card shared by console pages, ops pages and forms
 * (console-ia §7, ops-console §5): shows the error message plus a copyable
 * `request_id`. Uses the shared Alert (danger) so E2E can locate
 * `[data-slot='alert-root']` and `[data-testid='request-id']`.
 */
export function ErrorAlert({
  message,
  requestId,
  className,
}: {
  message: string;
  requestId?: string | null;
  className?: string;
}) {
  return (
    <Alert status="danger" role="alert" className={className}>
      <Alert.Indicator />
      <Alert.Content>
        <Alert.Title>{message}</Alert.Title>
        {requestId ? (
          <Alert.Description>
            <span className="inline-flex flex-wrap items-center gap-1.5">
              <span>request_id:</span>
              <code
                className="select-all rounded bg-default px-1.5 py-0.5 font-mono text-xs text-foreground"
                data-testid="request-id"
              >
                {requestId}
              </code>
              <CopyButton value={requestId} copyLabel="复制 request_id" variant="ghost" />
            </span>
          </Alert.Description>
        ) : null}
      </Alert.Content>
    </Alert>
  );
}
