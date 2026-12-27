"use client";

import { useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Button } from "@heroui/react";
import {
  AlertDialog,
  CopyButton,
  EmptyState,
  Spinner,
  TitledCard,
  showSuccessToast,
} from "@/components/ui";
import { KeyIcon, RotateIcon } from "@/components/icons";
import {
  ConsoleErrorCard,
  OneTimeSecretModal,
  StatusChip,
  type OneTimeSecret,
} from "@/components/console";
import { useSession } from "@/components/session/SessionProvider";
import { requestJson } from "@/lib/api";
import {
  personalKeyDisplay,
  shouldShowPersonalKeyEmptyState,
} from "@/lib/personalModel";
import type {
  PersonalAPIKeyItem,
  PersonalAPIKeySecretResp,
} from "@/lib/consoleTypes";
import { consoleActionError, isUnauthorized } from "@/lib/consoleModel";

/**
 * 「我的 API Key」card on `/personal` (console-ia §5.9, ADR-0023): the
 * session user's own Personal API Key. Every active role (including Viewer)
 * can generate or rotate it; the plaintext is shown exactly once in the
 * shared OneTimeSecretModal with the forced「我已保存」confirmation. Without an
 * active project the card shows a hint linking to /projects instead of a
 * generate button.
 */
export function PersonalKeyCard({
  initialKey,
  hasActiveProject,
}: {
  initialKey: PersonalAPIKeyItem | null;
  hasActiveProject: boolean;
}) {
  const router = useRouter();
  const { csrfToken } = useSession();
  // The server-rendered key is the source of truth after router.refresh(); a
  // key created or rotated in this session shows its one-time secret until the
  // user confirms saving it.
  const key = initialKey;
  const [secret, setSecret] = useState<OneTimeSecret | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const [rotateOpen, setRotateOpen] = useState(false);

  const createKey = async () => {
    if (pending) return;
    setPending(true);
    setError(null);
    try {
      const resp = await requestJson<PersonalAPIKeySecretResp>("/personal/api-key", {
        method: "POST",
        csrfToken,
      });
      setSecret({
        title: "个人 API Key 已生成",
        label: "个人 API Key 明文",
        secret: resp.secret,
        note: `绑定项目：${resp.key.project_name} · 明文仅显示这一次，请立即复制保存。`,
      });
      showSuccessToast("个人 API Key 已生成");
      router.refresh();
    } catch (err) {
      if (isUnauthorized(err)) {
        router.replace("/login");
        router.refresh();
        return;
      }
      setError(consoleActionError(err));
    } finally {
      setPending(false);
    }
  };

  const rotateKey = async () => {
    if (pending) return;
    setPending(true);
    setError(null);
    try {
      const resp = await requestJson<PersonalAPIKeySecretResp>("/personal/api-key/rotate", {
        method: "POST",
        csrfToken,
      });
      setSecret({
        title: "个人 API Key 已重置",
        label: "新的个人 API Key 明文",
        secret: resp.secret,
        note: `已重新绑定项目：${resp.key.project_name} · 旧 Key 已立即失效，新明文仅显示这一次，请立即复制保存。`,
      });
      showSuccessToast("个人 API Key 已重置");
      setRotateOpen(false);
      router.refresh();
    } catch (err) {
      if (isUnauthorized(err)) {
        setRotateOpen(false);
        router.replace("/login");
        router.refresh();
        return;
      }
      setError(consoleActionError(err));
    } finally {
      setPending(false);
    }
  };

  const display = key ? personalKeyDisplay(key) : null;
  const showEmpty = shouldShowPersonalKeyEmptyState({
    key,
    hasActiveProject,
    error: error !== null,
  });

  return (
    <>
      <TitledCard
        title="我的 API Key"
        data-testid="personal-key-card"
        headerAction={
          key ? (
            <Button
              size="sm"
              variant="secondary"
              onPress={() => {
                setError(null);
                setRotateOpen(true);
              }}
              isDisabled={pending}
            >
              <RotateIcon className="size-4" />
              重置 Key
            </Button>
          ) : null
        }
      >
        <div className="flex flex-col gap-4">
          {error && !rotateOpen ? (
            <ConsoleErrorCard message={error.message} requestId={error.requestId} />
          ) : null}

          {key && display ? (
            <dl className="flex flex-col gap-4">
              <div className="flex flex-col gap-1.5">
                <dt className="text-xs font-medium text-muted">密钥（掩码）</dt>
                <dd className="flex items-center gap-1.5">
                  <code
                    data-testid="personal-key-masked"
                    className="whitespace-nowrap font-mono text-sm text-foreground"
                  >
                    {display.masked}
                  </code>
                  <CopyButton value={display.masked} copyLabel="复制掩码" variant="ghost" size="sm" />
                </dd>
              </div>
              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
                <div className="flex flex-col gap-1.5">
                  <dt className="text-xs font-medium text-muted">状态</dt>
                  <dd>
                    <StatusChip
                      label={display.statusLabel}
                      tone={display.statusTone}
                      data-testid="personal-key-status"
                    />
                  </dd>
                </div>
                <div className="flex flex-col gap-1.5">
                  <dt className="text-xs font-medium text-muted">绑定项目</dt>
                  <dd className="text-sm text-foreground" data-testid="personal-key-project">
                    {display.projectName}
                  </dd>
                </div>
                <div className="flex flex-col gap-1.5">
                  <dt className="text-xs font-medium text-muted">创建时间</dt>
                  <dd className="text-sm text-muted" data-testid="personal-key-created">
                    {display.createdText}
                  </dd>
                </div>
                <div className="flex flex-col gap-1.5">
                  <dt className="text-xs font-medium text-muted">最后使用时间</dt>
                  <dd className="text-sm text-muted" data-testid="personal-key-last-used">
                    {display.lastUsedText}
                  </dd>
                </div>
              </div>
              <p className="text-xs leading-5 text-muted">
                个人 API Key 以你的身份调用 <code className="font-mono">/v1</code>，请求落在绑定项目上，并同时受该项目配额与你的个人额度约束。
              </p>
            </dl>
          ) : !hasActiveProject ? (
            <EmptyState
              icon={<KeyIcon />}
              title="暂无可用项目"
              description="请先创建项目后再生成个人 API Key。"
              action={
                <Link
                  href="/projects"
                  data-testid="personal-key-create-project-link"
                  className="inline-flex h-9 items-center rounded-xl bg-accent px-3 text-sm font-medium text-accent-foreground"
                >
                  去创建项目
                </Link>
              }
            />
          ) : showEmpty ? (
            <EmptyState
              icon={<KeyIcon />}
              title="还没有个人 API Key"
              description="生成后明文仅显示一次，请立即保存；之后卡片只显示掩码与状态。任何人都无法查看你的 Key 明文。"
              action={
                <Button
                  size="sm"
                  variant="primary"
                  onPress={() => {
                    void createKey();
                  }}
                  isDisabled={pending}
                >
                  {pending ? (
                    <>
                      <Spinner size="sm" label="生成中" />
                      生成中…
                    </>
                  ) : (
                    "生成我的 API Key"
                  )}
                </Button>
              }
            />
          ) : (
            <EmptyState
              icon={<KeyIcon />}
              title="无法加载个人 API Key"
              description="请稍后重试，或刷新页面。"
              action={
                <Button size="sm" variant="secondary" onPress={() => router.refresh()}>
                  重试
                </Button>
              }
            />
          )}
        </div>
      </TitledCard>

      <AlertDialog
        isOpen={rotateOpen}
        onOpenChange={(open) => {
          if (!open && !pending) setRotateOpen(false);
        }}
        title="确认重置个人 API Key？"
        confirmLabel="确认重置"
        confirmVariant="danger"
        status="danger"
        isDismissDisabled={pending}
        onConfirm={rotateKey}
      >
        <div className="flex flex-col gap-2 text-sm leading-6 text-muted">
          <p>
            重置会立即吊销当前个人 API Key 并生成一把新的 Key（无宽限期，旧 Key 立刻失效），新 Key 会重新绑定当前最早的可用项目。
          </p>
          <p>新 Key 明文仅显示一次，请立即复制保存。</p>
          {error && rotateOpen ? (
            <ConsoleErrorCard message={error.message} requestId={error.requestId} />
          ) : null}
          {pending ? <Spinner size="sm" label="提交中" /> : null}
        </div>
      </AlertDialog>

      <OneTimeSecretModal secret={secret} onClose={() => setSecret(null)} />
    </>
  );
}
