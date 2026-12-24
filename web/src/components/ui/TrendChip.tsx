import type { ReactNode } from "react";
import { Chip, cn } from "@heroui/react";
import { ArrowDownIcon, ArrowUpIcon } from "@/components/icons";
import type { TrendColor } from "@/lib/trend";

export type TrendChipColor = TrendColor;
export type TrendChipVariant = "soft" | "tertiary";

export type TrendChipProps = {
  /** `success` = green ↑, `danger` = red ↓, `neutral` = grey with no arrow. */
  color?: TrendChipColor;
  /** `soft` = tinted pill (KPI cards); `tertiary` = transparent background (inline stat rows). */
  variant?: TrendChipVariant;
  className?: string;
  /** Percentage copy, e.g. "3.3%" or "−2.1%". */
  children: ReactNode;
};

/**
 * TrendChip Primitive: an arrow icon + percentage in the success-soft (green,
 * up), danger-soft (red, down) and neutral (grey, no arrow) variants, built on
 * the open-source HeroUI Chip.
 */
export function TrendChip({
  color = "neutral",
  variant = "soft",
  className,
  children,
}: TrendChipProps) {
  return (
    <Chip
      color={color === "neutral" ? "default" : color}
      variant={variant}
      size="sm"
      data-trend={color}
      className={cn("h-5 gap-1 px-1.5 py-0 leading-5", className)}
    >
      {color === "success" ? (
        <ArrowUpIcon className="size-3 shrink-0" strokeWidth={1.75} />
      ) : null}
      {color === "danger" ? (
        <ArrowDownIcon className="size-3 shrink-0" strokeWidth={1.75} />
      ) : null}
      <Chip.Label className="px-0">{children}</Chip.Label>
    </Chip>
  );
}
