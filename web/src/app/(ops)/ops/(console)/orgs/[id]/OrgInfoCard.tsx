import { Card } from "@heroui/react";
import { CopyButton } from "@/components/ui";
import { formatTime } from "@/lib/format";
import type { OpsOrgItem } from "@/lib/opsModel";

/** Organization information card (ops-console §5). */
export function OrgInfoCard({ org }: { org: OpsOrgItem }) {
  const rows: { label: string; value: string; copy?: boolean }[] = [
    { label: "Organization ID", value: org.id, copy: true },
    { label: "名称", value: org.name },
    { label: "状态", value: org.status },
    { label: "成员数", value: String(org.member_count) },
    { label: "项目数", value: String(org.project_count) },
    { label: "创建时间", value: formatTime(org.created_at) },
  ];
  return (
    <Card role="group" aria-label="Organization 信息">
      <Card.Header>
        <Card.Title className="text-base">Organization 信息</Card.Title>
      </Card.Header>
      <Card.Content>
        <dl className="grid grid-cols-1 gap-x-6 gap-y-3 sm:grid-cols-2">
          {rows.map((row) => (
            <div key={row.label} className="flex min-w-0 flex-col gap-0.5">
              <dt className="text-xs font-medium text-muted">{row.label}</dt>
              <dd className="flex min-w-0 items-center gap-1.5 text-sm text-foreground">
                <span className={row.copy ? "truncate font-mono text-xs" : "truncate"}>
                  {row.value}
                </span>
                {row.copy ? <CopyButton value={row.value} copyLabel={`复制${row.label}`} variant="ghost" /> : null}
              </dd>
            </div>
          ))}
        </dl>
      </Card.Content>
    </Card>
  );
}
