import { OpsListSkeleton } from "@/components/ops";

/** Route-level loading skeleton for the `(ops)` console pages (ops-console §5). */
export default function OpsConsoleLoading() {
  return <OpsListSkeleton title="加载中" />;
}
