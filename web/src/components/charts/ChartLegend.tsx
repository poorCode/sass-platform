import { cn } from "@heroui/react";

export type ChartLegendItem = {
  /** Stable item id, also written to the dot's `data-legend-dot`. */
  id: string;
  /** Visible legend label, e.g. "Organic". */
  label: string;
  /** Dot colour (CSS colour or `var(--chart-*)`). */
  color: string;
};

export type ChartLegendProps = {
  /** Legend entries in display order. */
  items: readonly ChartLegendItem[];
  /** Value of the list's `data-slot` attribute, e.g. "traffic-legend". */
  dataSlot?: string;
  className?: string;
};

/**
 * Non-clickable chart legend primitive: a horizontal list of muted 12px
 * labels, each preceded by a coloured 12px dot. Labels are plain text (no
 * buttons or roles) so legends stay inert.
 */
export function ChartLegend({ items, dataSlot, className }: ChartLegendProps) {
  return (
    <ul
      data-slot={dataSlot}
      className={cn("flex items-center gap-3", className)}
    >
      {items.map((item) => (
        <li key={item.id} className="flex items-center gap-1.5 text-xs text-muted">
          <span
            aria-hidden="true"
            data-legend-dot={item.id}
            className="size-3 shrink-0 rounded-full"
            style={{ backgroundColor: item.color }}
          />
          {item.label}
        </li>
      ))}
    </ul>
  );
}