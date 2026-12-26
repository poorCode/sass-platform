"use client";

import { useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Button, Card, Input, Label, ListBox, Select, Table } from "@heroui/react";
import {
  AlertDialog,
  CopyButton,
  EmptyState,
  FormField,
  Modal,
  Skeleton,
  Spinner,
  TitledCard,
  showSuccessToast,
} from "@/components/ui";
import {
  ConsoleErrorCard,
  OneTimeSecretModal,
  StatusChip,
  type OneTimeSecret,
} from "@/components/console";
import { useSession } from "@/components/session/SessionProvider";
import { requestJson } from "@/lib/api";
import { buildQueryString } from "@/lib/query";
import { formatTime } from "@/lib/format";
import {
  canWriteKeys,
  consoleActionError,
  isUnauthorized,
  keyStatusLabel,
  keyStatusTone,
  maskApiKey,
  validateCreateKeyForm,
  validateRename,
} from "@/lib/consoleModel";
import { localDateTimeToRfc3339 } from "@/lib/consoleModel";
import type {
  APIKeyItem,
  APIKeySecretResp,
  AuditEventListResp,
} from "@/lib/consoleTypes";

type KeysManagerProps = {
  role: string;
  project: { id: string; name: string; status: string } | null;
  initialStatus: string;
  initialQ: string;
  cursor: string;
  nextCursor: string | null;
  keys: APIKeyItem[];
  error: { message: string; requestId: string | null } | null;
};

const STATUS_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "全部状态" },
  { value: "active", label: "启用中" },
  { value: "disabled", label: "已禁用" },
  { value: "revoked", label: "已吊销" },
];

/**
 * API Key 管理 client surface (console-ia §5.2): search + status filter
 * (URL-driven `?q=&status=&cursor=`), table with masked keys, create
 * (one-time plaintext + forced confirmation), rotate (new plaintext), rename,
 * disable/enable, revoke (AlertDialog) and key events (Owner/Admin). Write
 * actions are hidden for Viewer roles (`canWriteKeys`).
 */
export function KeysManager({
  role,
  project,
  initialStatus,
  initialQ,
  cursor,
  nextCursor,
  keys,
  error,
}: KeysManagerProps) {
  const router = useRouter();
  const { csrfToken } = useSession();
  const writable = canWriteKeys(role);
  const archived = project?.status === "archived";

  // Local copies keyed by the server-provided values so the URL drives filter
  // state (the page re-renders with new props after navigation).
  const [q, setQ] = useState(initialQ);
  const [status, setStatus] = useState(initialStatus || "");
  const [createOpen, setCreateOpen] = useState(false);
  const [secret, setSecret] = useState<OneTimeSecret | null>(null);
  const [activeKey, setActiveKey] = useState<{
    key: APIKeyItem;
    dialog: "rotate" | "revoke" | "rename" | "events";
  } | null>(null);
  const [rowError, setRowError] = useState<{
    keyId: string;
    message: string;
    requestId: string | null;
  } | null>(null);
  const [pendingToggle, setPendingToggle] = useState<string | null>(null);

  const navigate = (updates: { q?: string; status?: string; cursor?: string }) => {
    if (!project) return;
    const next = buildQueryString({
      project: project.id,
      q: updates.q ?? initialQ,
      status: updates.status ?? initialStatus,
      cursor: updates.cursor ?? "",
    });
    router.push(next ? `/keys?${next}` : "/keys");
  };

  const filtered = useMemo(() => {
    const query = initialQ.trim().toLowerCase();
    return keys.filter((key) => {
      if (initialStatus && key.status !== initialStatus) return false;
      if (
        query &&
        !key.name.toLowerCase().includes(query) &&
        !key.last4.toLowerCase().includes(query)
      ) {
        return false;
      }
      return true;
    });
  }, [keys, initialQ, initialStatus]);

  const clearFilters = () => {
    setQ("");
    setStatus("");
    navigate({ q: "", status: "", cursor: "" });
  };

  const canCreate = Boolean(project) && writable && !archived;

  return (
    <div className="flex flex-col gap-4">
      {project ? (
        <p className="text-sm text-muted" data-testid="project-hint">
          当前项目：<span className="font-medium text-foreground">{project.name}</span>
          {" · "}
          <Link href="/projects" className="text-accent underline-offset-4 hover:underline">
            管理项目
          </Link>
        </p>
      ) : null}

      {archived ? (
        <div
          role="status"
          data-testid="archived-banner"
          className="rounded-xl border border-warning/30 bg-warning/10 px-3 py-2 text-sm text-foreground"
        >
          该项目已归档，API Key 为只读；恢复项目后才能写入或调用。
        </div>
      ) : null}

      {error ? <ConsoleErrorCard message={error.message} requestId={error.requestId} /> : null}

      <TitledCard
        title={`API Key${filtered.length > 0 ? `（${filtered.length}）` : ""}`}
        headerAction={
          canCreate ? (
            <Button size="sm" variant="primary" onPress={() => setCreateOpen(true)}>
              创建 API Key
            </Button>
          ) : null
        }
      >
        <Card.Content className="flex flex-col gap-3">
          {project ? (
            <div className="flex flex-wrap items-end gap-3">
              <Select
                className="w-[160px]"
                aria-label="状态筛选"
                selectedKey={status || "all"}
                onSelectionChange={(key) => {
                  if (key === null) return;
                  const next = String(key) === "all" ? "" : String(key);
                  setStatus(next);
                  navigate({ q: q.trim(), status: next, cursor: "" });
                }}
              >
                <Label className="text-xs font-medium text-muted">状态</Label>
                <Select.Trigger>
                  <Select.Value />
                  <Select.Indicator />
                </Select.Trigger>
                <Select.Popover>
                  <ListBox aria-label="状态选项">
                    {STATUS_FILTERS.map((option) => (
                      <ListBox.Item
                        key={option.value || "all"}
                        id={option.value || "all"}
                        textValue={option.label}
                      >
                        {option.label}
                        <ListBox.ItemIndicator />
                      </ListBox.Item>
                    ))}
                  </ListBox>
                </Select.Popover>
              </Select>
              <form
                role="search"
                aria-label="搜索 API Key"
                className="flex min-w-[220px] flex-1 flex-wrap items-end gap-2"
                onSubmit={(event) => {
                  event.preventDefault();
                  navigate({ q: q.trim(), status, cursor: "" });
                }}
              >
                <FormField
                  label="搜索 Key 名称或后缀"
                  name="q"
                  type="search"
                  placeholder="输入名称或 sk-… 后四位"
                  value={q}
                  onValueChange={setQ}
                  className="min-w-[180px] flex-1"
                />
                <Button type="submit" size="sm">
                  搜索
                </Button>
              </form>
              {initialQ || initialStatus ? (
                <Button size="sm" variant="ghost" onPress={clearFilters}>
                  清除筛选
                </Button>
              ) : null}
            </div>
          ) : null}

          {!project ? (
            <EmptyState
              title="还没有可用的项目"
              description="API Key 挂在项目下，请先创建项目后再创建 API Key。"
              action={
                <Link
                  href="/projects"
                  className="inline-flex h-9 items-center rounded-xl bg-accent px-3 text-sm font-medium text-accent-foreground"
                >
                  去创建项目
                </Link>
              }
            />
          ) : filtered.length === 0 && !error ? (
            initialQ || initialStatus ? (
              <EmptyState
                title="没有符合条件的 API Key"
                description="请调整搜索关键词或状态筛选。"
                action={
                  <Button size="sm" variant="secondary" onPress={clearFilters}>
                    清除筛选
                  </Button>
                }
              />
            ) : (
              <EmptyState
                title="创建第一把 API Key"
                description={
                  writable
                    ? "创建后明文仅显示一次，请立即保存；之后只能用 sk-… 后四位识别。"
                    : "当前项目还没有 API Key；查看者角色只读，请联系管理员或开发者创建。"
                }
                action={
                  canCreate ? (
                    <Button size="sm" variant="primary" onPress={() => setCreateOpen(true)}>
                      创建 API Key
                    </Button>
                  ) : undefined
                }
              />
            )
          ) : filtered.length > 0 ? (
            <div className="overflow-hidden rounded-xl">
              <Table role="group" aria-label="API Key 列表 table">
                <Table.ScrollContainer role="group" aria-label="API Key 列表 table scroller">
                  <Table.Content aria-label="API Key 列表" className="min-w-[960px]">
                    <Table.Header>
                      <Table.Column isRowHeader>名称</Table.Column>
                      <Table.Column>密钥（掩码）</Table.Column>
                      <Table.Column>状态</Table.Column>
                      <Table.Column>创建人</Table.Column>
                      <Table.Column>创建时间</Table.Column>
                      <Table.Column>最后使用时间</Table.Column>
                      <Table.Column className="text-end">操作</Table.Column>
                    </Table.Header>
                    <Table.Body>
                      {filtered.map((apiKey) => (
                        <KeyRow
                          key={apiKey.id}
                          apiKey={apiKey}
                          role={role}
                          writable={writable && !archived}
                          error={rowError?.keyId === apiKey.id ? rowError : null}
                          onAction={(key, dialog) => {
                            setRowError(null);
                            if (dialog === "disable" || dialog === "enable") {
                              toggleKeyEnabled(key);
                              return;
                            }
                            setActiveKey({ key, dialog });
                          }}
                        />
                      ))}
                    </Table.Body>
                  </Table.Content>
                </Table.ScrollContainer>
              </Table>
            </div>
          ) : null}

          {nextCursor || cursor ? (
            <div className="flex justify-end gap-2">
              {cursor ? (
                <Button
                  size="sm"
                  variant="ghost"
                  onPress={() => navigate({ q: q.trim(), status, cursor: "" })}
                >
                  返回第一页
                </Button>
              ) : null}
              {nextCursor ? (
                <Button
                  size="sm"
                  variant="secondary"
                  onPress={() => navigate({ q: q.trim(), status, cursor: nextCursor })}
                >
                  加载更多
                </Button>
              ) : null}
            </div>
          ) : null}
        </Card.Content>
      </TitledCard>

      <CreateKeyDialog
        isOpen={createOpen}
        onOpenChange={setCreateOpen}
        projectId={project?.id ?? ""}
        onCreated={(resp) => {
          setCreateOpen(false);
          setSecret({
            title: "API Key 已创建",
            label: "API Key 明文",
            secret: resp.secret,
            note: `名称：${resp.key.name} · 明文仅显示这一次，请立即复制保存。`,
          });
          showSuccessToast("API Key 已创建");
          router.refresh();
        }}
      />

      {activeKey && (activeKey.dialog === "rotate" || activeKey.dialog === "revoke") ? (
        <KeyConfirmDialog
          key={`${activeKey.key.id}:${activeKey.dialog}:${activeKey.key.status}`}
          apiKey={activeKey.key}
          kind={activeKey.dialog}
          onClose={() => setActiveKey(null)}
          onError={(err) => setRowError({ keyId: activeKey.key.id, ...err })}
          onSecret={setSecret}
          onChanged={() => router.refresh()}
        />
      ) : null}

      {activeKey?.dialog === "rename" ? (
        <RenameKeyDialog
          key={`${activeKey.key.id}:${activeKey.key.name}`}
          apiKey={activeKey.key}
          isOpen
          onOpenChange={(open) => {
            if (!open) setActiveKey(null);
          }}
          onRenamed={() => {
            showSuccessToast("API Key 已重命名");
            setActiveKey(null);
            router.refresh();
          }}
        />
      ) : null}

      {activeKey?.dialog === "events" ? (
        <KeyEventsDialog
          key={activeKey.key.id}
          apiKey={activeKey.key}
          isOpen
          onOpenChange={(open) => {
            if (!open) setActiveKey(null);
          }}
        />
      ) : null}

      <OneTimeSecretModal secret={secret} onClose={() => setSecret(null)} />
    </div>
  );

  function toggleKeyEnabled(key: APIKeyItem) {
    if (pendingToggle) return;
    setPendingToggle(key.id);
    setRowError(null);
    void (async () => {
      const path = key.status === "active" ? "disable" : "enable";
      try {
        await requestJson<APIKeyItem>(`/keys/${encodeURIComponent(key.id)}/${path}`, {
          method: "POST",
          csrfToken,
        });
        showSuccessToast(path === "disable" ? "API Key 已禁用" : "API Key 已启用");
        router.refresh();
      } catch (err) {
        if (isUnauthorized(err)) {
          router.replace("/login");
          router.refresh();
          return;
        }
        const info = consoleActionError(err);
        setRowError({ keyId: key.id, message: info.message, requestId: info.requestId });
      } finally {
        setPendingToggle(null);
      }
    })();
  }
}

// ---------------------------------------------------------------------------
// Row actions
// ---------------------------------------------------------------------------

function KeyRow({
  apiKey,
  role,
  writable,
  error,
  onAction,
}: {
  apiKey: APIKeyItem;
  role: string;
  writable: boolean;
  error: { message: string; requestId: string | null } | null;
  onAction: (
    key: APIKeyItem,
    dialog: "rotate" | "revoke" | "rename" | "events" | "disable" | "enable",
  ) => void;
}) {
  const canSeeEvents = role === "owner" || role === "admin";
  const revoked = apiKey.status === "revoked";

  return (
    <Table.Row id={apiKey.id}>
      <Table.Cell className="font-medium">{apiKey.name}</Table.Cell>
      <Table.Cell>
        <span className="inline-flex items-center gap-1">
          <code className="font-mono text-xs">{maskApiKey(apiKey.last4)}</code>
          <CopyButton
            value={maskApiKey(apiKey.last4)}
            copyLabel="复制掩码"
            variant="ghost"
            size="sm"
          />
        </span>
      </Table.Cell>
      <Table.Cell>
        <StatusChip label={keyStatusLabel(apiKey.status)} tone={keyStatusTone(apiKey.status)} />
      </Table.Cell>
      <Table.Cell className="text-sm text-muted">{apiKey.created_by}</Table.Cell>
      <Table.Cell className="text-sm text-muted">{formatTime(apiKey.created_at)}</Table.Cell>
      <Table.Cell className="text-sm text-muted">
        {apiKey.last_used_at ? formatTime(apiKey.last_used_at) : "从未使用"}
      </Table.Cell>
      <Table.Cell>
        <div className="flex flex-wrap items-center justify-end gap-1">
          {writable && !revoked ? (
            <>
              <Button size="sm" variant="tertiary" onPress={() => onAction(apiKey, "rotate")}>
                轮换
              </Button>
              <Button
                size="sm"
                variant="tertiary"
                onPress={() => onAction(apiKey, apiKey.status === "active" ? "disable" : "enable")}
              >
                {apiKey.status === "active" ? "禁用" : "启用"}
              </Button>
              <Button size="sm" variant="tertiary" onPress={() => onAction(apiKey, "rename")}>
                重命名
              </Button>
              <Button size="sm" variant="danger-soft" onPress={() => onAction(apiKey, "revoke")}>
                吊销
              </Button>
            </>
          ) : null}
          {canSeeEvents ? (
            <Button size="sm" variant="ghost" onPress={() => onAction(apiKey, "events")}>
              事件
            </Button>
          ) : null}
        </div>
        {error ? (
          <div className="mt-2">
            <ConsoleErrorCard message={error.message} requestId={error.requestId} />
          </div>
        ) : null}
      </Table.Cell>
    </Table.Row>
  );
}

function KeyConfirmDialog({
  apiKey,
  kind,
  onClose,
  onError,
  onSecret,
  onChanged,
}: {
  apiKey: APIKeyItem;
  kind: "rotate" | "revoke";
  onClose: () => void;
  onError: (error: { message: string; requestId: string | null }) => void;
  onSecret: (secret: OneTimeSecret) => void;
  onChanged: () => void;
}) {
  const { csrfToken } = useSession();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const isRotate = kind === "rotate";

  const confirm = async () => {
    if (pending) return;
    setPending(true);
    setError(null);
    try {
      if (isRotate) {
        const resp = await requestJson<APIKeySecretResp>(
          `/keys/${encodeURIComponent(apiKey.id)}/rotate`,
          { method: "POST", csrfToken },
        );
        onSecret({
          title: "API Key 已轮换",
          label: "新 API Key 明文",
          secret: resp.secret,
          note: `旧 Key「${apiKey.name}」已立即吊销，新 Key 与旧 Key 同名且过期时间不变。请立即保存新明文。`,
        });
        showSuccessToast("API Key 已轮换");
      } else {
        await requestJson(`/keys/${encodeURIComponent(apiKey.id)}`, { method: "DELETE", csrfToken });
        showSuccessToast("API Key 已吊销");
      }
      onClose();
      onChanged();
    } catch (err) {
      if (isUnauthorized(err)) {
        onClose();
        return;
      }
      const info = consoleActionError(err);
      setError(info);
      onError(info);
    } finally {
      setPending(false);
    }
  };

  return (
    <AlertDialog
      isOpen
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
      title={
        isRotate
          ? `确认轮换 API Key「${apiKey.name}」？`
          : `确认吊销 API Key「${apiKey.name}」？`
      }
      confirmLabel={isRotate ? "确认轮换" : "确认吊销"}
      confirmVariant="danger"
      status="danger"
      onConfirm={confirm}
    >
      <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
        {isRotate ? (
          <p>
            轮换会原子地创建一把同名的全新 Key 并立即吊销旧 Key（无宽限期）。新 Key 明文仅显示一次，旧 Key 会立刻失效。
          </p>
        ) : (
          <p>
            吊销后该 Key 立即失效且<strong className="text-foreground">不可恢复</strong>。请确认没有线上服务仍在使用它。
          </p>
        )}
        {pending ? <Spinner size="sm" label="提交中" /> : null}
        {error ? <ConsoleErrorCard message={error.message} requestId={error.requestId} /> : null}
      </div>
    </AlertDialog>
  );
}

function RenameKeyDialog({
  apiKey,
  isOpen,
  onOpenChange,
  onRenamed,
}: {
  apiKey: APIKeyItem;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  onRenamed: () => void;
}) {
  if (!isOpen) return null;
  return (
    <RenameKeyBody
      key={`${apiKey.id}:${apiKey.name}`}
      apiKey={apiKey}
      onOpenChange={onOpenChange}
      onRenamed={onRenamed}
    />
  );
}

function RenameKeyBody({
  apiKey,
  onOpenChange,
  onRenamed,
}: {
  apiKey: APIKeyItem;
  onOpenChange: (open: boolean) => void;
  onRenamed: () => void;
}) {
  const { csrfToken } = useSession();
  const [name, setName] = useState(apiKey.name);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const submit = async () => {
    if (submitting) return;
    const validation = validateRename(name, "Key");
    if (validation) {
      setFieldError(validation);
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await requestJson<APIKeyItem>(`/keys/${encodeURIComponent(apiKey.id)}`, {
        method: "PATCH",
        csrfToken,
        body: { name: name.trim() },
      });
      onRenamed();
    } catch (err) {
      const info = consoleActionError(err);
      setError(info);
      if (isUnauthorized(err)) {
        onOpenChange(false);
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title="重命名 API Key"
      description="仅修改显示名称，不影响密钥本身。"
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
          label="Key 名称"
          name="rename-key"
          value={name}
          onValueChange={(value) => {
            setName(value);
            setFieldError(null);
          }}
          error={fieldError}
          isRequired
          isDisabled={submitting}
        />
        {error ? <ConsoleErrorCard message={error.message} requestId={error.requestId} /> : null}
      </div>
    </Modal>
  );
}

function KeyEventsDialog({
  apiKey,
  isOpen,
  onOpenChange,
}: {
  apiKey: APIKeyItem;
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  if (!isOpen) return null;
  return <KeyEventsBody key={apiKey.id} apiKey={apiKey} onOpenChange={onOpenChange} />;
}

function KeyEventsBody({
  apiKey,
  onOpenChange,
}: {
  apiKey: APIKeyItem;
  onOpenChange: (open: boolean) => void;
}) {
  const [state, setState] = useState<{
    loading: boolean;
    error: { message: string; requestId: string | null } | null;
    items: { event_id: string; action: string; actor: string; created_at: string }[];
  }>({ loading: true, error: null, items: [] });

  useEffect(() => {
    let cancelled = false;
    requestJson<AuditEventListResp>(
      `/keys/${encodeURIComponent(apiKey.id)}/events?limit=50`,
    )
      .then((resp) => {
        if (cancelled) return;
        setState({
          loading: false,
          error: null,
          items: resp.items.map((item) => ({
            event_id: item.event_id,
            action: item.action,
            actor: item.actor,
            created_at: item.created_at,
          })),
        });
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setState({ loading: false, error: consoleActionError(err), items: [] });
      });
    return () => {
      cancelled = true;
    };
  }, [apiKey.id]);

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title={`审计事件 · ${apiKey.name}`}
      description="该 API Key 的创建、重命名、禁用、启用、轮换与吊销记录（最近 50 条）。"
      className="sm:max-w-[640px]"
      footer={
        <Button slot="close" variant="tertiary">
          关闭
        </Button>
      }
    >
      {state.loading ? (
        <div className="flex flex-col gap-2">
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-4/5" />
          <Skeleton className="h-4 w-3/5" />
        </div>
      ) : state.error ? (
        <ConsoleErrorCard message={state.error.message} requestId={state.error.requestId} />
      ) : state.items.length === 0 ? (
        <p className="text-sm text-muted">该 Key 暂无审计事件。</p>
      ) : (
        <ul className="flex flex-col gap-2">
          {state.items.map((item) => (
            <li
              key={item.event_id}
              className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-separator px-3 py-2 text-sm"
            >
              <span className="font-mono text-xs text-foreground">{item.action}</span>
              <span className="text-xs text-muted">
                {item.actor} · {formatTime(item.created_at)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  );
}

function CreateKeyDialog({
  isOpen,
  onOpenChange,
  projectId,
  onCreated,
}: {
  isOpen: boolean;
  onOpenChange: (open: boolean) => void;
  projectId: string;
  onCreated: (resp: APIKeySecretResp) => void;
}) {
  if (!isOpen) return null;
  return (
    <CreateKeyBody
      projectId={projectId}
      onOpenChange={onOpenChange}
      onCreated={onCreated}
    />
  );
}

function CreateKeyBody({
  projectId,
  onOpenChange,
  onCreated,
}: {
  projectId: string;
  onOpenChange: (open: boolean) => void;
  onCreated: (resp: APIKeySecretResp) => void;
}) {
  const { csrfToken } = useSession();
  const router = useRouter();
  const [name, setName] = useState("");
  const [expiresAt, setExpiresAt] = useState("");
  const [fieldErrors, setFieldErrors] = useState<{ name?: string; expiresAt?: string }>({});
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const submit = async () => {
    if (submitting) return;
    const rfc = expiresAt.trim() ? localDateTimeToRfc3339(expiresAt) : "";
    const errors = validateCreateKeyForm({ name, expiresAt: rfc });
    setFieldErrors(errors);
    if (Object.keys(errors).length > 0) {
      setError({ message: "请修正表单中标红的字段", requestId: null });
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      const body: { name: string; expires_at?: string } = { name: name.trim() };
      if (rfc) body.expires_at = rfc;
      const resp = await requestJson<APIKeySecretResp>(
        `/projects/${encodeURIComponent(projectId)}/keys`,
        { method: "POST", csrfToken, body },
      );
      onCreated(resp);
    } catch (err) {
      if (isUnauthorized(err)) {
        router.replace("/login");
        router.refresh();
        return;
      }
      setError(consoleActionError(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      isOpen
      onOpenChange={onOpenChange}
      title="创建 API Key"
      description="创建后明文仅显示一次；请填写名称，可选设置过期时间（最长 1 年）。"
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
      <div className="flex flex-col gap-4">
        <FormField
          label="名称"
          name="key-name"
          placeholder="如 ci-pipeline"
          value={name}
          onValueChange={(value) => {
            setName(value);
            setFieldErrors((prev) => ({ ...prev, name: undefined }));
          }}
          error={fieldErrors.name}
          isRequired
          isDisabled={submitting}
        />
        <div className="flex flex-col gap-1.5">
          <label htmlFor="key-expires-at" className="text-sm font-medium text-foreground">
            过期时间（可选）
          </label>
          <Input
            id="key-expires-at"
            type="datetime-local"
            value={expiresAt}
            onChange={(event) => {
              setExpiresAt(event.target.value);
              setFieldErrors((prev) => ({ ...prev, expiresAt: undefined }));
            }}
            aria-invalid={fieldErrors.expiresAt ? true : undefined}
            disabled={submitting}
          />
          {fieldErrors.expiresAt ? (
            <p role="alert" className="text-xs text-danger">
              {fieldErrors.expiresAt}
            </p>
          ) : (
            <p className="text-xs text-muted">留空表示不过期；过期时间最长 1 年。</p>
          )}
        </div>
        {error ? <ConsoleErrorCard message={error.message} requestId={error.requestId} /> : null}
      </div>
    </Modal>
  );
}
