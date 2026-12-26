import type { Metadata } from "next";
import Link from "next/link";
import { Card } from "@heroui/react";
import { PageContainer } from "@/components/shell/PageContainer";
import { ConsoleErrorCard, RetryButton } from "@/components/console";
import { EmptyState, TitledCard } from "@/components/ui";
import { pageFetch, param, type SearchParams } from "@/lib/consoleServer";
import { isOverviewRange, type OverviewRange } from "@/lib/consoleModel";
import { requireSession } from "@/lib/session";
import { getRouteById } from "@/lib/routes";
import { OverviewDashboard } from "./OverviewDashboard";
import type { CallRecordListResp, UsageSummaryResp } from "@/lib/consoleTypes";

export const metadata: Metadata = {
  title: getRouteById("overview")?.title,
};

// Request-time page: session cookie and URL query are read on every request,
// so navigation blocks. A layout's `instant = false` does not cover child
// pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/` — 概览 (console-ia §5.1): 4 KPI cards (requests / tokens / error rate /
 * avg latency) for the selected range (24h / 7d / 30d, written to `?range=`),
 * a usage curve card (requests/tokens toggle, links to `/usage`) and the
 * latest 5 anomaly calls (row click → `/logs?request_id=...`). A fresh org
 * with no calls shows a guide to create an API Key.
 */
export default async function OverviewPage({
  searchParams,
}: {
  searchParams: Promise<SearchParams>;
}) {
  const params = await searchParams;
  await requireSession();
  const rawRange = param(params, "range");
  const range: OverviewRange = isOverviewRange(rawRange) ? rawRange : "24h";

  const [summaryRes, anomaliesRes] = await Promise.all([
    pageFetch<UsageSummaryResp>(`/usage/summary?range=${range}`),
    pageFetch<CallRecordListResp>("/call-records?status=error&limit=5"),
  ]);

  if (!summaryRes.ok) {
    return (
      <PageContainer width="wide">
        <ConsoleErrorCard message={summaryRes.message} requestId={summaryRes.requestId} />
        <div>
          <RetryButton />
        </div>
      </PageContainer>
    );
  }
  const summary = summaryRes.data;
  const anomalies = anomaliesRes.ok ? anomaliesRes.data.items : [];
  const anomaliesError = anomaliesRes.ok
    ? null
    : { message: anomaliesRes.message, requestId: anomaliesRes.requestId };
  const hasCalls = summary.requests > 0 || summary.series.length > 0;

  return (
    <PageContainer width="wide">
      {!hasCalls && anomalies.length === 0 && !anomaliesError ? (
        <TitledCard title="开始使用">
          <Card.Content>
            <EmptyState
              title="还没有调用数据"
              description="创建 API Key 并完成第一次调用后，这里会展示请求数、token 用量、错误率与延迟。"
              action={
                <Link
                  href="/keys"
                  className="inline-flex h-9 items-center rounded-xl bg-accent px-3 text-sm font-medium text-accent-foreground"
                >
                  创建 API Key →
                </Link>
              }
            />
          </Card.Content>
        </TitledCard>
      ) : (
        <OverviewDashboard
          range={range}
          summary={summary}
          anomalies={anomalies}
          anomaliesError={anomaliesError}
        />
      )}
    </PageContainer>
  );
}
