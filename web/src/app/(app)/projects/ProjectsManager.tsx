"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Table } from "@heroui/react";
import {
  AlertDialog,
  ClearFiltersButton,
  EmptyState,
  FormField,
  Modal,
  Pagination,
  RowActionButtons,
  SearchCapsule,
  Spinner,
  ErrorAlert,
} from "@/components/ui";
import { ArchiveIcon, PencilIcon, RestoreIcon, TrashIcon } from "@/components/icons";
import {
  StatusChip,
  useConsoleAction,
} from "@/components/console";
import { buildQueryString } from "@/lib/query";
import { cursorPager } from "@/lib/cursorPagination";
import { formatTime } from "@/lib/format";
import {
  canManageProjects,
  projectStatusLabel,
  validateCreateProjectName,
  validateRename,
} from "@/lib/consoleModel";
import type { ProjectItem } from "@/lib/consoleTypes";

/**
 * 项目 client surface (console-ia §5.5): search capsule (`?q=` on the project
 * name), table with status badges, create, rename, archive/unarchive (confirm)
 * and delete (current password required, §8), cursor pagination (`?cursor=`).
 * Developer/Viewer see a read-only view (`canManageProjects`).
 */
export function ProjectsManager({
  role,
  projects,
  initialQ,
  cursorTrail,
  nextCursor,
}: {
  role: string;
  projects: ProjectItem[];
  initialQ: string;
  /** Cursor trail from the URL (page N carries N − 1 cursors). */
  cursorTrail: string[];
  nextCursor: string | null;
}) {
  const pager = cursorPager(cursorTrail, nextCursor);
  const router = useRouter();
  const archiveAction = useConsoleAction();
  const writable = canManageProjects(role);
  const [createOpen, setCreateOpen] = useState(false);
  const [active, setActive] = useState<{
    project: ProjectItem;
    dialog: "rename" | "archive" | "delete";
  } | null>(null);

  const navigate = (
    updates: { q?: string; cursor?: string },
    opts: { replace?: boolean } = {},
  ) => {
    const query = buildQueryString({
      q: updates.q ?? initialQ,
      cursor: updates.cursor ?? "",
    });
    const href = query ? `/projects?${query}` : "/projects";
    if (opts.replace) {
      router.replace(href);
    } else {
      router.push(href);
    }
  };

  const toggleArchive = async (project: ProjectItem) => {
    const archived = project.status === "archived";
    const path = archived ? "unarchive" : "archive";
    const outcome = await archiveAction.run(
      () =>
        archiveAction.request<ProjectItem>(`/projects/${encodeURIComponent(project.id)}/${path}`, {
          method: "POST",
        }),
      { key: project.id, successMessage: archived ? "项目已恢复" : "项目已归档" },
    );
    if (outcome.ok || outcome.kind === "session_expired") setActive(null);
  };

  return (
    <div className="flex flex-col gap-4">
      <div role="search" aria-label="搜索项目" className="flex flex-wrap items-center gap-2">
        <SearchCapsule
          label="搜索项目名称"
          placeholder="输入项目名称"
          value={initialQ}
          onCommit={(next) => navigate({ q: next, cursor: "" }, { replace: true })}
        />
        {initialQ ? <ClearFiltersButton onClear={() => navigate({ q: "", cursor: "" })} /> : null}
        {writable ? (
          <div className="ml-auto">
            <Button size="sm" variant="primary" onPress={() => setCreateOpen(true)}>
              新建项目
            </Button>
          </div>
        ) : null}
      </div>

      {projects.length === 0 ? (
        <div className="rounded-2xl bg-surface">
          {initialQ.trim() ? (
            <EmptyState
              title="没有符合条件的项目"
              description="请调整搜索关键词，或清除搜索查看全部项目。"
              action={
                <Button size="sm" variant="secondary" onPress={() => navigate({ q: "", cursor: "" })}>
                  清除筛选
                </Button>
              }
            />
          ) : (
            <EmptyState
              title="还没有项目"
              description={
                writable
                  ? "项目用于隔离 API Key 与用量；创建第一个项目后即可在「API Key」页面创建密钥。"
                  : "当前组织还没有项目；只有所有者或管理员可以创建项目。"
              }
              action={
                writable ? (
                  <Button size="sm" variant="primary" onPress={() => setCreateOpen(true)}>
                    新建项目
                  </Button>
                ) : undefined
              }
            />
          )}
        </div>
      ) : (
        <Table role="group" aria-label="项目列表 table">
          <Table.ScrollContainer role="group" aria-label="项目列表 table scroller">
            <Table.Content aria-label="项目列表" className="min-w-[720px]">
              <Table.Header>
                <Table.Column isRowHeader>名称</Table.Column>
                <Table.Column>状态</Table.Column>
                <Table.Column>创建时间</Table.Column>
                <Table.Column className="text-end">操作</Table.Column>
              </Table.Header>
              <Table.Body>
                {projects.map((project) => (
                  <ProjectRow
                    key={project.id}
                    project={project}
                    writable={writable}
                    error={archiveAction.errorKey === project.id ? archiveAction.error : null}
                    onAction={(p, dialog) => {
                      archiveAction.clearError();
                      setActive({ project: p, dialog });
                    }}
                  />
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer>
        </Table>
      )}

      <Pagination
        totalPages={pager.totalPages}
        page={pager.page}
        onPageChange={(next) =>
          navigate({ cursor: pager.cursorForPage(next) })
        }
        ariaLabel="项目列表分页"
      />

      <CreateProjectDialog isOpen={createOpen} onOpenChange={setCreateOpen} />

      {active?.dialog === "archive" ? (
        <ProjectArchiveDialog
          key={`${active.project.id}:${active.project.status}`}
          project={active.project}
          pending={archiveAction.pending}
          error={archiveAction.errorKey === active.project.id ? archiveAction.error : null}
          onClose={() => setActive(null)}
          onConfirm={() => void toggleArchive(active.project)}
        />
      ) : null}

      {active?.dialog === "rename" ? (
        <RenameProjectDialog
          key={`${active.project.id}:${active.project.name}`}
          project={active.project}
          isOpen
          onOpenChange={(open) => {
            if (!open) setActive(null);
          }}
          onRenamed={() => setActive(null)}
        />
      ) : null}

      {active?.dialog === "delete" ? (
        <DeleteProjectDialog
          key={active.project.id}
          project={active.project}
          onOpenChange={(open) => {
            if (!open) setActive(null);
          }}
          onDeleted={() => setActive(null)}
        />
      ) : null}
    </div>
  );
}

function ProjectArchiveDialog({
  project,
  pending,
  error,
  onClose,
  onConfirm,
}: {
  project: ProjectItem;
  pending: boolean;
  error: { message: string; requestId: string | null } | null;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const archived = project.status === "archived";
  return (
    <AlertDialog
      isOpen
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
      title={archived ? `确认恢复项目「${project.name}」？` : `确认归档项目「${project.name}」？`}
      confirmLabel={archived ? "确认恢复" : "确认归档"}
      confirmVariant="primary"
      status={archived ? "accent" : "warning"}
      onConfirm={async () => {
        onConfirm();
      }}
    >
      <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
        {archived ? (
          <p>恢复后项目重新可调用，其下未吊销的 API Key 会重新生效。</p>
        ) : (
          <p>
            归档后项目变为<strong className="text-foreground">只读</strong>，其下 API Key 立即无法调用；可随时恢复。
          </p>
        )}
        {pending ? <Spinner size="sm" label="提交中" /> : null}
        {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </div>
    </AlertDialog>
  );
}

function ProjectRow({
  project,
  writable,
  error,
  onAction,
}: {
  project: ProjectItem;
  writable: boolean;
  error: { message: string; requestId: string | null } | null;
  onAction: (project: ProjectItem, dialog: "rename" | "archive" | "delete") => void;
}) {
  const archived = project.status === "archived";
  return (
    <Table.Row id={project.id}>
      <Table.Cell className="font-medium">{project.name}</Table.Cell>
      <Table.Cell>
        <span className="inline-flex flex-wrap items-center gap-1.5">
          <StatusChip
            label={projectStatusLabel(project.status)}
            tone={archived ? "warning" : "success"}
          />
          {archived ? (
            <span data-testid="archived-readonly-badge" className="text-xs text-muted">
              已归档 · 只读
            </span>
          ) : null}
        </span>
      </Table.Cell>
      <Table.Cell className="text-sm text-muted">{formatTime(project.created_at)}</Table.Cell>
      <Table.Cell>
        {writable ? (
          <RowActionButtons
            actions={[
              {
                label: "改名",
                icon: <PencilIcon />,
                onPress: () => onAction(project, "rename"),
              },
              {
                label: archived ? "恢复" : "归档",
                icon: archived ? <RestoreIcon /> : <ArchiveIcon />,
                onPress: () => onAction(project, "archive"),
              },
              ...(!archived
                ? [
                    {
                      label: "删除",
                      icon: <TrashIcon />,
                      tone: "danger" as const,
                      onPress: () => onAction(project, "delete"),
                    },
                  ]
                : []),
            ]}
          />
        ) : (
          <div className="flex justify-end">
            <span className="text-xs text-muted">只读</span>
          </div>
        )}
        {error ? (
          <div className="mt-2">
            <ErrorAlert message={error.message} requestId={error.requestId} />
          </div>
        ) : null}
      </Table.Cell>
    </Table.Row>
  );
}

function RenameProjectDialog({
  project,
  isOpen,
  onOpenChange,
  onRenamed,
}: {
  project: ProjectItem;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onRenamed: () => void;
}) {
  if (!isOpen) return null;
  return (
    <RenameProjectBody
      key={`${project.id}:${project.name}`}
      project={project}
      onOpenChange={onOpenChange}
      onRenamed={onRenamed}
    />
  );
}

function RenameProjectBody({
  project,
  onOpenChange,
  onRenamed,
}: {
  project: ProjectItem;
  onOpenChange: (open: boolean) => void;
  onRenamed: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [name, setName] = useState(project.name);
  const [fieldError, setFieldError] = useState<string | null>(null);

  const submit = async () => {
    const validation = validateRename(name, "项目");
    if (validation) {
      setFieldError(validation);
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<ProjectItem>(`/projects/${encodeURIComponent(project.id)}`, {
          method: "PATCH",
          body: { name: name.trim() },
        }),
      { successMessage: "项目已改名", onSuccess: () => onRenamed() },
    );
    if (outcome.kind === "session_expired") onOpenChange(false);
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title="项目改名"
      description="同一组织内活动项目名称不能重复。"
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="保存中" />
                保存中…
              </>
            ) : (
              "保存"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <FormField
          label="项目名称"
          name="project-name"
          value={name}
          onValueChange={(value) => {
            setName(value);
            setFieldError(null);
          }}
          error={fieldError}
          isRequired
          isDisabled={submitting}
        />
        {error ? <ErrorAlert message={error.message} requestId={error.requestId} /> : null}
      </div>
    </Modal>
  );
}

function DeleteProjectDialog({
  project,
  onOpenChange,
  onDeleted,
}: {
  project: ProjectItem;
  onOpenChange: (open: boolean) => void;
  onDeleted: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [password, setPassword] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);

  const submit = async () => {
    if (!password) {
      setFieldError("请输入当前密码以确认删除");
      return;
    }
    const outcome = await action.run(
      () =>
        action.request(`/projects/${encodeURIComponent(project.id)}`, {
          method: "DELETE",
          body: { password },
        }),
      { successMessage: "项目已删除", onSuccess: () => onDeleted() },
    );
    if (outcome.kind === "session_expired") {
      onOpenChange(false);
      return;
    }
    if (outcome.kind === "error") {
      const { param, message } = outcome.error;
      if (param === "password" || message === "邮箱或密码错误") {
        setFieldError(message);
      }
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title={`删除项目「${project.name}」`}
      description="删除后项目及其全部 API Key 立即失效且不可恢复；请输入当前账号密码确认。"
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button variant="danger" isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="删除中" />
                删除中…
              </>
            ) : (
              "确认删除"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <FormField
          label="当前密码"
          name="current-password"
          type="password"
          autoComplete="current-password"
          value={password}
          onValueChange={(value) => {
            setPassword(value);
            setFieldError(null);
          }}
          error={fieldError}
          isRequired
          isDisabled={submitting}
        />
        {error && !fieldError ? (
          <ErrorAlert message={error.message} requestId={error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}

function CreateProjectDialog({
  isOpen,
  onOpenChange,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  if (!isOpen) return null;
  return (
    <CreateProjectBody
      onOpenChange={onOpenChange}
      onCreated={() => onOpenChange(false)}
    />
  );
}

function CreateProjectBody({
  onOpenChange,
  onCreated,
}: {
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}) {
  const action = useConsoleAction();
  const { pending: submitting, error } = action;
  const [name, setName] = useState("");
  const [fieldError, setFieldError] = useState<string | null>(null);

  const submit = async () => {
    const validation = validateCreateProjectName(name);
    if (validation) {
      setFieldError(validation);
      return;
    }
    const outcome = await action.run(
      () =>
        action.request<ProjectItem>("/projects", {
          method: "POST",
          body: { name: name.trim() },
        }),
      { successMessage: "项目已创建", onSuccess: () => onCreated() },
    );
    if (outcome.kind === "session_expired") {
      onOpenChange(false);
      return;
    }
    if (outcome.kind === "error" && outcome.error.param === "name") {
      setFieldError(outcome.error.message);
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title="新建项目"
      description="项目用于隔离 API Key、用量与配额；同一组织内活动项目名称不能重复。"
      footer={
        <>
          <Button slot="close" variant="tertiary" isDisabled={submitting}>
            取消
          </Button>
          <Button isDisabled={submitting} onPress={() => void submit()}>
            {submitting ? (
              <>
                <Spinner size="sm" label="创建中" />
                创建中…
              </>
            ) : (
              "创建"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-3">
        <FormField
          label="项目名称"
          name="project-name"
          placeholder="如 生产环境"
          value={name}
          onValueChange={(value) => {
            setName(value);
            setFieldError(null);
          }}
          error={fieldError}
          isRequired
          isDisabled={submitting}
        />
        {error && !fieldError ? (
          <ErrorAlert message={error.message} requestId={error.requestId} />
        ) : null}
      </div>
    </Modal>
  );
}
