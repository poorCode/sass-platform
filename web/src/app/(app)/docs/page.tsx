import type { Metadata } from "next";
import { PageContainer } from "@/components/shell/PageContainer";
import { TitledCard } from "@/components/ui";
import { errorCatalogEntries } from "@/lib/errorCatalog";
import { getRouteById } from "@/lib/routes";

export const metadata: Metadata = {
  title: getRouteById("docs")?.title,
};

/**
 * /docs — 接入文档与错误码 (docs/operations/observability.md §7, T-OBS-04).
 *
 * The error-code table is rendered from the generated catalog
 * (`lib/errorCatalog.ts`, sourced from docs/api/v1-contract.md §5.2 by
 * `cmd/errorcatalog`). The wider 接入文档 and model/pricing sections arrive
 * with IMP-14 (W2 控制台业务页面).
 */
export default function DocsPage() {
  const entries = errorCatalogEntries();
  return (
    <PageContainer width="narrow">
      <TitledCard title="错误码表">
        <p className="text-sm leading-6 text-muted">
          错误响应的统一 envelope 为
          <code className="mx-1 rounded bg-default/40 px-1">
            {"{ error: { message, type, param, code, request_id } }"}
          </code>
          。排查时请优先记录响应头 <code className="mx-1">x-request-id</code>
          ，在「调用记录」中按 request_id 搜索。
        </p>
        <div className="mt-4 overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-xs text-muted">
              <tr>
                <th className="py-2 pr-4 font-medium">HTTP</th>
                <th className="py-2 pr-4 font-medium">code</th>
                <th className="py-2 pr-4 font-medium">中文说明</th>
                <th className="py-2 pr-4 font-medium">建议动作</th>
                <th className="py-2 font-medium">可重试</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((entry) => (
                <tr key={entry.code} className="border-t border-divider align-top">
                  <td className="py-2 pr-4 tabular-nums">{entry.status}</td>
                  <td className="py-2 pr-4 font-mono text-xs">{entry.code}</td>
                  <td className="py-2 pr-4">{entry.description}</td>
                  <td className="py-2 pr-4">{entry.action}</td>
                  <td className="py-2">{entry.retryable ? "是" : "否"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </TitledCard>
      <TitledCard title="接入文档与模型价格">
        <p className="text-sm leading-6 text-muted">
          完整的接入文档与模型价格表将在控制台业务页面接入（IMP-14）。
        </p>
      </TitledCard>
    </PageContainer>
  );
}
