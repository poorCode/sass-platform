import type { ReactNode } from "react";
import { cn } from "@heroui/react";

export type EmptyStateProps = {
  /** Optional leading visual (icon illustration). */
  icon?: ReactNode;
  title: ReactNode;
  description?: ReactNode;
  /** Primary action (e.g. a `<Button>` or `<Link>`). */
  action?: ReactNode;
  className?: string;
};

/**
 * Empty-state block for lists, tables and chart regions
 * (docs/architecture/console-ia.md §7): centered icon/title/description plus
 * an optional primary action button.
 */
export function EmptyState({ icon, title, description, action, className }: EmptyStateProps) {
  return (
    <div
      className={cn(
        "flex flex-col items-center justify-center gap-2 rounded-2xl px-6 py-10 text-center",
        className,
      )}
    >
      {icon ? (
        <div className="mb-1 flex size-10 items-center justify-center rounded-full bg-default text-muted [&>svg]:size-5">
          {icon}
        </div>
      ) : null}
      <p className="text-sm font-semibold leading-5 text-foreground">{title}</p>
      {description ? (
        <p className="max-w-sm text-sm leading-6 text-muted">{description}</p>
      ) : null}
      {action ? <div className="mt-2">{action}</div> : null}
    </div>
  );
}
