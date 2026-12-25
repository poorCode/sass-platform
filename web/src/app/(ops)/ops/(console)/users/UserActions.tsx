"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { Button, Card } from "@heroui/react";
import { AlertDialog, Spinner, showSuccessToast } from "@/components/ui";
import { OneTimeSecret, OpsErrorAlert, useOpsSession } from "@/components/ops";
import { isApiError } from "@/lib/errors";
import { opsUserFacingError } from "@/lib/opsModel";
import { opsRequestJson } from "@/lib/opsApi";
import type {
  OpsResetPasswordResponse,
  OpsUserItem,
} from "@/lib/opsModel";

type ConfirmKind = "disable" | "reset" | null;

/**
 * User actions (ops-console §5): 停用 / 启用 / 生成密码重置链接. Disable and
 * reset require an AlertDialog confirmation; reset shows the one-time reset
 * link + token (copy buttons, shown only once). Success shows a Toast and
 * refreshes the search result.
 */
export function UserActions({ user }: { user: OpsUserItem }) {
  const router = useRouter();
  const { csrfToken } = useOpsSession();
  const [submitting, setSubmitting] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<ConfirmKind>(null);
  const [error, setError] = useState<{ message: string; requestId: string | null } | null>(null);
  const [resetResult, setResetResult] = useState<OpsResetPasswordResponse | null>(null);

  const run = async (action: "disable" | "enable" | "reset-password", successMessage: string) => {
    if (submitting) return;
    setSubmitting(action);
    setError(null);
    if (action === "reset-password") setResetResult(null);
    try {
      const path = `/users/${encodeURIComponent(user.user_id)}/${action}`;
      if (action === "reset-password") {
        const result = await opsRequestJson<OpsResetPasswordResponse>(path, {
          method: "POST",
          csrfToken,
        });
        setResetResult(result);
      } else {
        await opsRequestJson<OpsUserItem>(path, { method: "POST", csrfToken });
      }
      showSuccessToast(successMessage);
      router.refresh();
    } catch (err) {
      if (isApiError(err) && err.status === 401) {
        router.replace("/ops/login");
        router.refresh();
        return;
      }
      const info = opsUserFacingError(err);
      setError({ message: info.message, requestId: info.requestId });
    } finally {
      setSubmitting(null);
    }
  };

  const isActive = user.status === "active";

  return (
    <Card role="group" aria-label="用户操作">
      <Card.Header>
        <Card.Title className="text-base">账号操作</Card.Title>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        <p className="text-sm leading-6 text-muted">
          停用会撤销该用户在所有 Organization 的登录会话（Membership 保留，登录将被拒绝）；生成密码重置链接会撤销其全部会话并使旧的未用重置令牌失效，重置链接 1 小时内有效且仅可使用一次。
        </p>
        <div className="flex flex-wrap items-center gap-2">
          {isActive ? (
            <Button
              variant="danger"
              isDisabled={submitting !== null}
              onPress={() => setConfirm("disable")}
            >
              {submitting === "disable" ? (
                <>
                  <Spinner size="sm" label="提交中" />
                  停用中…
                </>
              ) : (
                "停用"
              )}
            </Button>
          ) : (
            <Button isDisabled={submitting !== null} onPress={() => void run("enable", "用户已启用")}>
              {submitting === "enable" ? (
                <>
                  <Spinner size="sm" label="提交中" />
                  启用中…
                </>
              ) : (
                "启用"
              )}
            </Button>
          )}
          <Button
            variant="secondary"
            isDisabled={submitting !== null}
            onPress={() => setConfirm("reset")}
          >
            {submitting === "reset-password" ? (
              <>
                <Spinner size="sm" label="提交中" />
                生成中…
              </>
            ) : (
              "生成密码重置链接"
            )}
          </Button>
        </div>
        {error ? <OpsErrorAlert message={error.message} requestId={error.requestId} /> : null}
        {resetResult ? (
          <OneTimeSecret
            title="密码重置链接仅显示这一次"
            linkLabel="重置链接"
            link={resetResult.reset_link}
            tokenLabel="一次性令牌"
            token={resetResult.token}
            note="请立即复制并通过线下渠道转交用户（对方在控制台 /reset/<token> 设置新密码，链接 1 小时内有效且仅可使用一次）。关闭或刷新页面后将无法再次查看。"
          />
        ) : null}
      </Card.Content>

      <AlertDialog
        isOpen={confirm === "disable"}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title="确认停用该用户？"
        confirmLabel="确认停用"
        confirmVariant="danger"
        status="danger"
        onConfirm={async () => {
          await run("disable", "用户已停用");
        }}
      >
        <p className="text-sm leading-6 text-muted">
          停用 <strong className="text-foreground">{user.email}</strong>{" "}
          将立即撤销其在所有 Organization 的登录会话，并拒绝后续登录；Membership 保留，可随时重新启用。
        </p>
      </AlertDialog>

      <AlertDialog
        isOpen={confirm === "reset"}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
        title="确认生成密码重置链接？"
        confirmLabel="生成重置链接"
        confirmVariant="primary"
        status="warning"
        onConfirm={async () => {
          await run("reset-password", "已生成密码重置链接");
        }}
      >
        <p className="text-sm leading-6 text-muted">
          将为 <strong className="text-foreground">{user.email}</strong>{" "}
          生成一次性密码重置链接（1 小时有效），同时撤销其全部登录会话并使旧的未用重置令牌失效。你无法看到用户的新密码。
        </p>
      </AlertDialog>
    </Card>
  );
}
