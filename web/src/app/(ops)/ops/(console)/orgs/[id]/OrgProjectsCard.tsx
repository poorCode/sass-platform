import { Card, Link, Table } from "@heroui/react";
import { EmptyState, Pagination, Tooltip } from "@/components/ui";
import { serializeCursorTrail } from "@/lib/cursorPagination";
import { OpsNavButton, OpsStatusChip } from "@/components/ops";
import { PencilIcon } from "@/components/icons";
import { formatTime } from "@/lib/format";
import {
  projectStatusLabel,
  quotaSummary,
  type OpsOrgProjectItem,
  type OpsQuotaResponse,
} from "@/lib/opsModel";
import { QuotaEditForm } from "./QuotaEditForm";

export type OrgProjectWithQuota = OpsOrgProjectItem & {
  quota: OpsQuotaResponse | null;
};

function projectStatusTone(status: string) {
  return status === "active" ? ("success" as const) : ("default" as const);
}

/**
 * Project list (status, current quota summary, quota edit link) and the
 * 4-dimension quota edit form for the selected project (ops-console §5).
 */
export function OrgProjectsCard({
  orgId,
  projects,
  selectedProjectId,
  page,
  totalPages,
  pageTrails,
}: {
  orgId: string;
  projects: OrgProjectWithQuota[];
  selectedProjectId: string;
  /** Current 1-based page. */
  page: number;
  /** Known page count (visited trail + a possible next page). */
  totalPages: number;
  /** Cursor trail for each page (index = page − 1). */
  pageTrails: readonly (readonly string[])[];
}) {
  const selected = projects.find((project) => project.id === selectedProjectId) ?? null;
  const baseHref = `/ops/orgs/${encodeURIComponent(orgId)}`;
  // Preserve the selected project when paging; page 1 carries no cursor.
  const pageHrefs = pageTrails.map((pageTrail) => {
    const query = new URLSearchParams();
    if (selectedProjectId) query.set("project", selectedProjectId);
    const cursorValue = serializeCursorTrail(pageTrail);
    if (cursorValue) query.set("cursor", cursorValue);
    const serialized = query.toString();
    return serialized ? `${baseHref}?${serialized}#quota-form` : baseHref;
  });

  return (
    <div className="flex flex-col gap-4">
      <Card role="group" aria-label="Project 列表">
        <Card.Header>
          <Card.Title className="text-base">Project 列表</Card.Title>
        </Card.Header>
        {projects.length === 0 ? (
          <Card.Content>
            <EmptyState
              title="该 Organization 暂无 Project"
              description="Project 由租户在控制台创建，创建后会显示在这里。"
            />
          </Card.Content>
        ) : (
          <Card.Content className="px-0 pb-0">
            <Table>
              <Table.ScrollContainer>
                <Table.Content aria-label="Project 列表" className="min-w-[900px]">
                  <Table.Header>
                    <Table.Column isRowHeader>项目名称</Table.Column>
                    <Table.Column>状态</Table.Column>
                    <Table.Column>当前配额</Table.Column>
                    <Table.Column>创建时间</Table.Column>
                    <Table.Column className="text-end">操作</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {projects.map((project) => (
                      <Table.Row key={project.id} id={project.id}>
                        <Table.Cell>
                          <div className="font-medium text-foreground">{project.name}</div>
                          <div className="text-xs text-muted">{project.id}</div>
                        </Table.Cell>
                        <Table.Cell>
                          <OpsStatusChip
                            label={projectStatusLabel(project.status)}
                            tone={projectStatusTone(project.status)}
                          />
                        </Table.Cell>
                        <Table.Cell>
                          <span className="text-sm text-muted">
                            {project.quota ? quotaSummary(project.quota) : "配额加载失败"}
                          </span>
                        </Table.Cell>
                        <Table.Cell>
                          <span className="text-sm text-muted">{formatTime(project.created_at)}</span>
                        </Table.Cell>
                        <Table.Cell className="text-end">
                          <div className="flex justify-end">
                            <Tooltip content="编辑配额">
                              <Link
                                href={`${baseHref}?project=${encodeURIComponent(project.id)}#quota-form`}
                                aria-label="编辑配额"
                                className="size-8 min-w-8 items-center justify-center rounded-full bg-default text-foreground no-underline outline-none transition-colors hover:bg-default-hover hover:no-underline focus-visible:ring-2 focus-visible:ring-focus"
                              >
                                <PencilIcon className="size-4" />
                              </Link>
                            </Tooltip>
                          </div>
                        </Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>
          </Card.Content>
        )}
        {totalPages > 1 ? (
          <Card.Footer>
            <Pagination
              className="w-full"
              totalPages={totalPages}
              page={page}
              pageHrefs={pageHrefs}
              ariaLabel="Project 列表分页"
            />
          </Card.Footer>
        ) : null}
      </Card>

      {selected ? (
        <div id="quota-form" className="scroll-mt-20">
          <QuotaEditForm
            key={`${selected.id}:${selected.quota?.project_version ?? "none"}`}
            projectId={selected.id}
            projectName={selected.name}
            quota={selected.quota}
          />
        </div>
      ) : (
        <Card role="group" aria-label="配额编辑">
          <Card.Header>
            <Card.Title className="text-base">配额编辑</Card.Title>
          </Card.Header>
          <Card.Content>
            <EmptyState
              title="暂无可编辑配额的项目"
              description="选择一个 Project 后可在此编辑其 RPM / TPM / 并发 / 月度 token 额度。"
              action={
                projects.length > 0 ? (
                  <OpsNavButton href={baseHref} size="sm" variant="tertiary">
                    查看项目列表
                  </OpsNavButton>
                ) : undefined
              }
            />
          </Card.Content>
        </Card>
      )}
    </div>
  );
}
