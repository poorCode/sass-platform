"use client";

import { useEffect } from "react";
import { Button } from "@heroui/react";
import { reportClientError } from "@/components/ClientErrorReporter";

/**
 * Root error boundary (docs/operations/observability.md §6): reports the
 * error to `/console/api/client-errors` (deduped with the global
 * window.onerror listener; silent on failure) and offers a retry.
 */
export default function ErrorPage({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  useEffect(() => {
    reportClientError({
      message: error.message || "Unknown error",
      stack: error.stack,
      requestId: error.digest,
    });
  }, [error]);

  return (
    <main className="flex min-h-screen flex-col items-center justify-center gap-3 px-5 text-center">
      <p className="text-sm font-medium text-muted">错误</p>
      <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
        页面出错了
      </h1>
      <p className="max-w-md text-sm leading-6 text-muted">
        加载此页面时发生错误，请稍后重试。如果问题持续存在，请将页面地址与时间反馈给管理员。
      </p>
      <Button size="sm" onPress={reset} className="mt-2">
        重试
      </Button>
    </main>
  );
}
