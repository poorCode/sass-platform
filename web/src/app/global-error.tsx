"use client";

import { useEffect } from "react";
import { reportClientError } from "@/components/ClientErrorReporter";

/**
 * Root-layout error boundary: renders its own document when the root layout
 * itself fails and reports the error through the same silent client-errors
 * channel (docs/operations/observability.md §6).
 */
export default function GlobalErrorPage({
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
    <html lang="zh-CN" data-theme="light">
      <body
        style={{
          backgroundColor: "#f5f5f5",
          color: "#18181b",
          display: "flex",
          minHeight: "100vh",
          flexDirection: "column",
          alignItems: "center",
          justifyContent: "center",
          gap: 12,
          padding: 20,
          textAlign: "center",
          fontFamily:
            '-apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", "Noto Sans", Arial, sans-serif',
        }}
      >
        <h1 style={{ fontSize: 24, fontWeight: 600, margin: 0 }}>页面出错了</h1>
        <p style={{ fontSize: 14, color: "#71717a", margin: 0 }}>
          加载此页面时发生错误，请稍后重试。
        </p>
        <button
          type="button"
          onClick={reset}
          style={{
            marginTop: 8,
            borderRadius: 12,
            border: "1px solid #dddee0",
            background: "#ffffff",
            color: "#18181b",
            padding: "8px 16px",
            fontSize: 14,
          }}
        >
          重试
        </button>
      </body>
    </html>
  );
}
