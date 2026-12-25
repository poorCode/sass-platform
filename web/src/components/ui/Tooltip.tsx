"use client";

import type { ReactNode } from "react";
import { Tooltip as HeroTooltip } from "@heroui/react";

export type TooltipProps = {
  /** Trigger element (must be focusable). */
  children: ReactNode;
  /** Tooltip copy (Chinese). */
  content: ReactNode;
  placement?: "top" | "bottom" | "left" | "right";
  delay?: number;
};

/**
 * Console Tooltip primitive wrapping HeroUI v3 `Tooltip` with a zero default
 * delay and Chinese-friendly content (docs/architecture/console-ia.md §6).
 */
export function Tooltip({ children, content, placement = "top", delay = 0 }: TooltipProps) {
  return (
    <HeroTooltip delay={delay}>
      {children}
      <HeroTooltip.Content placement={placement}>
        <p>{content}</p>
      </HeroTooltip.Content>
    </HeroTooltip>
  );
}
