import type { ReactNode } from "react";
import { Button } from "@heroui/react";
import { Tooltip } from "./Tooltip";

export type RowActionButton = {
  /** Accessible name of the icon button, e.g. "View", "Edit", "Delete". */
  label: string;
  /** Project-owned 16px icon. */
  icon: ReactNode;
  /** `danger` renders the danger-soft tint (used for Delete); default is grey. */
  tone?: "default" | "danger";
  /** Click handler; omit to render a disabled button. */
  onPress?: () => void;
  isDisabled?: boolean;
};

/**
 * Row action icon buttons for the trailing 操作 column of list tables
 * (docs/architecture/console-ia.md §7「列表交互约定」): 32px round buttons
 * (`isIconOnly`, `tertiary` / `danger-soft`) with a `Tooltip` and a Chinese
 * `aria-label` matching the tooltip copy. Danger actions sit rightmost in the
 * caller's action list.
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
        <Tooltip key={action.label} content={action.label}>
          <Button
            isIconOnly
            size="sm"
            variant={action.tone === "danger" ? "danger-soft" : "tertiary"}
            aria-label={action.label}
            isDisabled={action.isDisabled || !action.onPress}
            onPress={() => action.onPress?.()}
            className="size-8 min-w-8 shrink-0 rounded-full [&>svg]:size-4"
          >
            {action.icon}
          </Button>
        </Tooltip>
      ))}
    </div>
  );
}
