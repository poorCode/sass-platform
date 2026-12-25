import { Skeleton as HeroSkeleton, cn } from "@heroui/react";

export type SkeletonProps = {
  className?: string;
  /** Rounded placeholder dimensions/utility classes, e.g. "h-4 w-3/5". */
  children?: never;
};

/** Loading placeholder wrapping HeroUI v3 `Skeleton`. */
export function Skeleton({ className }: SkeletonProps) {
  return <HeroSkeleton className={cn("rounded-lg", className)} aria-hidden="true" />;
}

/** A row of text skeleton lines used by list/table loading states. */
export function SkeletonLines({ lines = 3, className }: { lines?: number; className?: string }) {
  return (
    <div className={cn("flex w-full flex-col gap-2", className)} aria-hidden="true">
      {Array.from({ length: lines }, (_, index) => (
        <Skeleton key={index} className={index === lines - 1 ? "h-4 w-3/5" : "h-4 w-full"} />
      ))}
    </div>
  );
}
