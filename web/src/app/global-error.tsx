"use client";

import { useEffect } from "react";
import { reportClientError } from "@/components/ClientErrorReporter";

/**
 * Root-layout error boundary: renders its own document when the root layout
 * itself fails and reports the error through the same silent client-errors
 * channel (docs/operations/observability.md §6). It replaces the root layout,
 * so app CSS and the theme provider are not mounted: colours come from a
 * small inline stylesheet that follows the OS colour scheme.
 */
const ERROR_STYLES = `
  :root {
    color-scheme: light;
    --error-bg: #f5f5f5;
    --error-fg: #18181b;
    --error-muted: #71717a;
    --error-border: #dddee0;
    --error-surface: #ffffff;
  }
  @media (prefers-color-scheme: dark) {
    :root:not(.light):not([data-theme="light"]) {
      color-scheme: dark;
      --error-bg: #0f0f11;
      --error-fg: #fafafa;
      --error-muted: #a1a1aa;
      --error-border: #3a3a40;
      --error-surface: #1b1b1f;
    }
  }
  :root.dark, :root[data-theme="dark"] {
    color-scheme: dark;
    --error-bg: #0f0f11;
    --error-fg: #fafafa;
    --error-muted: #a1a1aa;
    --error-border: #3a3a40;
    --error-surface: #1b1b1f;
  }
  .global-error-body {
    background-color: var(--error-bg);
    color: var(--error-fg);
    display: flex;
    min-height: 100vh;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    gap: 12px;
    padding: 20px;
    text-align: center;
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", "Noto Sans", Arial, sans-serif;
  }
  .global-error-title { font-size: 24px; font-weight: 600; margin: 0; }
  .global-error-text { font-size: 14px; color: var(--error-muted); margin: 0; }
  .global-error-button {
    margin-top: 8px;
    border-radius: 12px;
    border: 1px solid var(--error-border);
    background: var(--error-surface);
    color: var(--error-fg);
    padding: 8px 16px;
    font-size: 14px;
  }
`;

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
    <html lang="zh-CN">
      <head>
        <style>{ERROR_STYLES}</style>
      </head>
      <body className="global-error-body">
        <h1 className="global-error-title">页面出错了</h1>
        <p className="global-error-text">加载此页面时发生错误，请稍后重试。</p>
        <button type="button" className="global-error-button" onClick={reset}>
          重试
        </button>
      </body>
    </html>
  );
}
