import type { ReactNode } from "react";
import { cn } from "@heroui/react";
import { CopyButton } from "./CopyButton";

export type CodeBlockProps = {
  /** Code text (also what the copy button copies). */
  code: string;
  /** Optional language label shown in the header (e.g. "bash", "python"). */
  language?: string;
  /** Optional title shown before the language label. */
  title?: ReactNode;
  /** Wrap long lines instead of horizontal scrolling. */
  wrap?: boolean;
  className?: string;
};

/**
 * Dependency-free code block primitive (docs/architecture/console-ia.md §6):
 * monospace `pre` with an optional header and a copy button. Synthetic
 * highlighting is intentionally omitted — the platform's docs page uses
 * plain text code blocks.
 */
export function CodeBlock({ code, language, title, wrap = false, className }: CodeBlockProps) {
  return (
    <div
      className={cn(
        "overflow-hidden rounded-xl border border-separator bg-surface",
        className,
      )}
    >
      {title || language ? (
        <div className="flex items-center justify-between gap-2 border-b border-separator px-3 py-2">
          <span className="min-w-0 truncate text-xs font-medium text-muted">
            {title}
            {title && language ? " · " : null}
            {language}
          </span>
          <CopyButton value={code} copyLabel="复制代码" variant="ghost" />
        </div>
      ) : (
        <div className="flex justify-end px-2 pt-2">
          <CopyButton value={code} copyLabel="复制代码" variant="ghost" />
        </div>
      )}
      <pre
        className={cn(
          "bg-surface px-3 py-2.5 text-xs leading-5 text-foreground",
          wrap ? "whitespace-pre-wrap break-words" : "overflow-x-auto",
        )}
      >
        <code>{code}</code>
      </pre>
    </div>
  );
}
