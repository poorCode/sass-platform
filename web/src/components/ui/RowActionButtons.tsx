import type { ReactNode } from "react";
import { Button } from "@heroui/react";

export type RowActionButton = {
  /** Accessible name of the icon button, e.g. "View", "Edit", "Delete". */
  label: string;
  /** Project-owned 16px icon. */
  icon: ReactNode;
  /** `danger` renders the danger-soft tint (used for Delete); default is grey. */
  tone?: "default" | "danger";
};

/**
 * Round 32px row action icon buttons (View eye, Edit pencil, grey; Delete
 * trash, danger-soft) for the trailing Actions column of sortable tables.
 */
export function RowActionButtons({
  actions,
}: {
  actions: readonly RowActionButton[];
}) {
  return (
    <div
      data-slot="row-actions"
      className="flex items-center justify-end gap-0.5"
    >
      {actions.map((action) => (
        <Button
          key={action.label}
          isIconOnly
          size="sm"
          variant={action.tone === "danger" ? "danger-soft" : "tertiary"}
          aria-label={action.label}
          className="size-8 min-w-8 shrink-0 rounded-full [&>svg]:size-4"
        >
          {action.icon}
        </Button>
      ))}
    </div>
  );
}
