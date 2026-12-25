"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Alert, Button, Card } from "@heroui/react";
import { FormField } from "@/components/ui";
import { requestJson } from "@/lib/api";
import { userFacingError } from "@/lib/errors";
import type { InvitationPreview } from "@/lib/authApi";

type InviteAcceptProps = {
  token: string;
  preview: InvitationPreview;
  loggedInEmail: string | null;
  loggedInAsInvitee: boolean;
  orgName: string;
  roleLabel: string;
  expiresLabel: string;
};

const MIN_PASSWORD_LENGTH = 12;

/**
 * Accept form for a pending invitation (docs/architecture/console-ia.md §5.8):
 * - no account yet (`has_account === false`): set + confirm a password, then
 *   `POST /auth/accept-invite` creates the account, logs in and lands on `/`;
 * - existing account: show the account email; if logged in as that account the
 *   form accepts immediately (`POST /auth/accept-invite` without a password),
 *   otherwise link to `/login?next=/invite/<token>` so the user logs in first
 *   and returns to accept automatically.
 */
export function InviteAccept({
  token,
  preview,
  loggedInEmail,
  loggedInAsInvitee,
  orgName,
  roleLabel,
  expiresLabel,
}: InviteAcceptProps) {
  const router = useRouter();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [requestId, setRequestId] = useState<string | null>(null);
  const [showExpiredView, setShowExpiredView] = useState(false);

  const isNewAccount = !preview.has_account;
  const loginHref = `/login?next=${encodeURIComponent(`/invite/${token}`)}`;

  // Existing account, logged in as that account: accept on arrival (the
  // "登录后回到本页自动接受" flow).
  const autoAccept = !isNewAccount && loggedInAsInvitee;

  const accept = async (body: Record<string, string>) => {
    setSubmitting(true);
    setError(null);
    setRequestId(null);
    try {
      await requestJson("/auth/accept-invite", {
        method: "POST",
        body: { token, ...body },
      });
      router.replace("/");
      router.refresh();
    } catch (err) {
      const info = userFacingError(err);
      setError(info.message);
      setRequestId(info.requestId);
      if (info.code === "invite_expired") {
        setShowExpiredView(true);
      }
      setSubmitting(false);
    }
  };

  useEffect(() => {
    if (!autoAccept) return;
    // Only on mount: the accept call is one-time. Deferred a microtask so the
    // state updates run outside the effect body.
    void Promise.resolve().then(() => accept({}));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoAccept]);

  const onSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;
    if (isNewAccount) {
      if (password.length < MIN_PASSWORD_LENGTH) {
        setError(`密码至少需要 ${MIN_PASSWORD_LENGTH} 位`);
        setRequestId(null);
        return;
      }
      if (password !== confirm) {
        setError("两次输入的密码不一致");
        setRequestId(null);
        return;
      }
      await accept({ password });
      return;
    }
    await accept({});
  };

  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-xl">接受邀请</Card.Title>
        <p className="text-sm leading-5 text-muted">
          {orgName} 邀请你以「{roleLabel}」身份加入。
        </p>
      </Card.Header>
      <Card.Content className="flex flex-col gap-4">
        <dl className="grid grid-cols-[72px_1fr] gap-x-3 gap-y-2 rounded-xl bg-default px-4 py-3 text-sm">
          <dt className="text-muted">组织</dt>
          <dd className="min-w-0 truncate font-medium text-foreground">{orgName}</dd>
          <dt className="text-muted">角色</dt>
          <dd className="font-medium text-foreground">{roleLabel}</dd>
          <dt className="text-muted">邀请人</dt>
          <dd className="min-w-0 truncate font-medium text-foreground">
            {preview.inviter === "system" ? "平台管理员" : preview.inviter}
          </dd>
          <dt className="text-muted">邮箱</dt>
          <dd className="min-w-0 truncate font-medium text-foreground">{preview.email}</dd>
          {expiresLabel ? (
            <>
              <dt className="text-muted">有效期至</dt>
              <dd className="font-medium text-foreground">{expiresLabel}</dd>
            </>
          ) : null}
        </dl>

        {showExpiredView ? (
          <Alert status="warning" role="alert">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>该邀请已过期或已被撤销</Alert.Title>
              <Alert.Description>请联系邀请你的组织管理员重新发送邀请。</Alert.Description>
            </Alert.Content>
          </Alert>
        ) : null}

        {!isNewAccount && !loggedInAsInvitee ? (
          <div className="flex flex-col gap-3">
            <Alert status="accent">
              <Alert.Indicator />
              <Alert.Content>
                <Alert.Title>该邮箱已有账号</Alert.Title>
                <Alert.Description>
                  请先登录 {preview.email} 对应的账号，登录后会自动回到本页接受邀请。
                </Alert.Description>
              </Alert.Content>
            </Alert>
            {loggedInEmail ? (
              <p className="text-sm leading-5 text-muted">
                当前已登录 {loggedInEmail}，与邀请邮箱不一致。
              </p>
            ) : null}
            <Button fullWidth onPress={() => router.push(loginHref)}>
              登录后接受邀请
            </Button>
          </div>
        ) : (
          <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
            {isNewAccount ? (
              <>
                <FormField
                  label="设置密码"
                  name="password"
                  type="password"
                  autoComplete="new-password"
                  placeholder={`至少 ${MIN_PASSWORD_LENGTH} 位`}
                  description="密码至少 12 位，且不能包含邮箱地址。"
                  value={password}
                  onValueChange={setPassword}
                  isRequired
                  isDisabled={submitting}
                />
                <FormField
                  label="确认密码"
                  name="confirm_password"
                  type="password"
                  autoComplete="new-password"
                  placeholder="再次输入密码"
                  value={confirm}
                  onValueChange={setConfirm}
                  isRequired
                  isDisabled={submitting}
                />
              </>
            ) : (
              <p className="text-sm leading-5 text-muted">
                将使用当前登录账号 {loggedInEmail} 接受邀请。
              </p>
            )}

            {error ? (
              <Alert status="danger" role="alert">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{error}</Alert.Title>
                  {requestId ? (
                    <Alert.Description>request_id: {requestId}</Alert.Description>
                  ) : null}
                </Alert.Content>
              </Alert>
            ) : null}

            <Button type="submit" fullWidth isPending={submitting} isDisabled={submitting}>
              {submitting
                ? autoAccept
                  ? "正在接受邀请…"
                  : "提交中…"
                : isNewAccount
                  ? "创建账号并加入"
                  : "接受邀请"}
            </Button>
          </form>
        )}
      </Card.Content>
    </Card>
  );
}
