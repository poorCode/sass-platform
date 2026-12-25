"use client";

import { useEffect, useRef, useState } from "react";
import { Button, cn } from "@heroui/react";
import { CheckIcon, CopyIcon } from "@/components/icons";

export type CopyButtonProps = {
  /** Text copied to the clipboard. */
  value: string;
  /** Visible label (omit for an icon-only button, whose aria-label is copyLabel). */
  label?: string;
  copyLabel?: string;
  copiedLabel?: string;
  size?: "sm" | "md" | "lg";
  variant?: "primary" | "secondary" | "tertiary" | "outline" | "ghost" | "danger" | "danger-soft";
  className?: string;
};

/**
 * Copy-to-clipboard button: shows a check icon for ~1.5s after copying and
 * announces the result to assistive tech (docs/architecture/console-ia.md §6).
 */
export function CopyButton({
  value,
  label,
  copyLabel = "复制",
  copiedLabel = "已复制",
  size = "sm",
  variant = "tertiary",
  className,
}: CopyButtonProps) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (timer.current) clearTimeout(timer.current);
    };
  }, []);

  const copy = async () => {
    try {
      if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(value);
      } else if (typeof document !== "undefined") {
        const area = document.createElement("textarea");
        area.value = value;
        area.setAttribute("readonly", "");
        area.style.position = "fixed";
        area.style.opacity = "0";
        document.body.appendChild(area);
        area.select();
        document.execCommand("copy");
        area.remove();
      }
      setCopied(true);
      if (timer.current) clearTimeout(timer.current);
      timer.current = setTimeout(() => setCopied(false), 1500);
    } catch {
      setCopied(false);
    }
  };

  return (
    <Button
      size={size}
      variant={variant}
      isIconOnly={!label}
      aria-label={label ? undefined : copied ? copiedLabel : copyLabel}
      onPress={() => {
        void copy();
      }}
      className={cn("shrink-0", className)}
    >
      {copied ? <CheckIcon className="size-4" /> : <CopyIcon className="size-4" />}
      {label ? <span>{copied ? copiedLabel : label}</span> : null}
    </Button>
  );
}
