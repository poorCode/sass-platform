import { PageContainer } from "@/components/shell/PageContainer";
import { Skeleton } from "@/components/ui";

/**
 * Route-level loading skeleton for the `(app)` console pages (IMP-14, spec
 * §15: 骨架加载). Rendered by Next inside the `(app)` layout while a Server
 * Component page is fetching; the AppShell (sidebar + header) stays mounted.
 */
export default function AppLoading() {
  return (
    <PageContainer>
      <div
        role="status"
        aria-label="加载中"
        className="flex w-full flex-col gap-4"
      >
        <Skeleton className="h-8 w-48" />
        <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
          <Skeleton className="h-24 w-full" />
        </div>
        <div className="flex flex-col gap-2 rounded-2xl bg-surface p-4">
          {Array.from({ length: 5 }, (_, index) => (
            <Skeleton key={index} className="h-10 w-full" />
          ))}
        </div>
      </div>
    </PageContainer>
  );
}
