import { Children, Fragment, type ReactNode } from "react";
import { Card, cn } from "@heroui/react";
import { TitledTermCard } from "./TitledCard";
import { TrendChip, type TrendChipVariant } from "./TrendChip";
import type { Trend } from "@/lib/trend";

export type { TrendChipVariant };

export type KpiTrend = Trend & {
  /** Defaults to `soft`; use `tertiary` for a transparent chip background. */
  variant?: TrendChipVariant;
};

export type KpiProps = {
  /** 14px muted title above the value. */
  title: string;
  /** 24px semibold value. */
  value: string;
  /** Optional supporting copy under the value (e.g. a model name or hint). */
  description?: ReactNode;
  /** Optional trend chip beside the value. */
  trend?: KpiTrend;
  /**
   * Render only the `<dt>`/`<dd>` pair without the HeroUI Card wrapper, for
   * KPIs that share one card (use inside `KpiGroup`).
   */
  bare?: boolean;
  className?: string;
};

/**
 * KPI Primitive: title (14px muted) over value (24px semibold) with a
 * TrendChip, built on the open-source HeroUI Card (titled via
 * TitledTermCard).
 *
 * - Standalone KPI card: default.
 * - Stats ribbon: render `bare` KPIs inside `KpiGroup`.
 */
export function Kpi({ title, value, description, trend, bare = false, className }: KpiProps) {
  const valueRow = (
    <dd className="flex flex-col gap-1">
      <span className="flex items-center justify-between gap-2">
        <span className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
          {value}
        </span>
        {trend ? (
          <TrendChip color={trend.color} variant={trend.variant}>
            {trend.value}
          </TrendChip>
        ) : null}
      </span>
      {description ? (
        <span className="truncate text-xs leading-4 text-muted">{description}</span>
      ) : null}
    </dd>
  );

  if (bare) {
    return (
      <>
        <dt className="flex items-center gap-2 text-sm font-medium leading-5 text-muted">
          {title}
        </dt>
        {valueRow}
      </>
    );
  }

  return (
    <TitledTermCard title={title} className={cn("gap-4", className)}>
      {valueRow}
    </TitledTermCard>
  );
}

export type KpiGroupProps = {
  /** `Kpi` cells rendered with `bare`; one per column of the ribbon. */
  children: ReactNode;
  className?: string;
  /** Accessible name for the ribbon group (e.g. "Stats summary"). */
  "aria-label"?: string;
};

/**
 * Horizontal KPI group variant: one white HeroUI Card split into equal cells
 * by vertical separators inset 16px top and bottom (a stats ribbon). Stays a
 * single row at every viewport width.
 */
export function KpiGroup({ children, className, "aria-label": ariaLabel }: KpiGroupProps) {
  const cells = Children.toArray(children);
  return (
    <Card
      role="group"
      aria-label={ariaLabel}
      className={cn("flex flex-row items-stretch gap-0 overflow-hidden p-0", className)}
    >
      {cells.map((child, index) => (
        <Fragment key={index}>
          {index > 0 ? (
            <span
              role="separator"
              aria-orientation="vertical"
              className="my-4 w-px shrink-0 self-stretch bg-separator"
            />
          ) : null}
          <dl className="flex flex-1 flex-col gap-4 p-4">{child}</dl>
        </Fragment>
      ))}
    </Card>
  );
}
