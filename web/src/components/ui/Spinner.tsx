"use client";

import { Spinner as HeroSpinner, cn } from "@heroui/react";

export type SpinnerProps = {
  size?: "sm" | "md" | "lg" | "xl";
  className?: string;
  /** Accessible label (Chinese default 加载中). */
  label?: string;
};

/** Console loading spinner wrapping HeroUI v3 `Spinner`. */
export function Spinner({ size = "md", className, label = "加载中" }: SpinnerProps) {
  return (
    <span role="status" aria-label={label} className="inline-flex items-center">
      <HeroSpinner size={size} className={cn("text-accent", className)} />
      <span className="sr-only">{label}</span>
    </span>
  );
}
