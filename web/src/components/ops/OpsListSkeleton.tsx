import { Skeleton } from "@/components/ui";

/** Loading skeleton for ops list/detail pages (ops-console §5: 骨架加载). */
export function OpsListSkeleton({ title = "加载中" }: { title?: string }) {
  return (
    <div
      role="status"
      aria-label={title}
      className="flex w-full flex-col gap-4"
    >
      <Skeleton className="h-8 w-48" />
      <Skeleton className="h-10 w-full max-w-xl" />
      <div className="flex flex-col gap-2 rounded-2xl bg-surface p-4">
        {Array.from({ length: 5 }, (_, index) => (
          <Skeleton key={index} className="h-10 w-full" />
        ))}
      </div>
    </div>
  );
}
