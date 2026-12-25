"use client";

import { useState, type FormEvent } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Alert, Button, Card } from "@heroui/react";
import { FormField } from "@/components/ui";
import { isApiError, requestJson } from "@/lib/api";
import { userFacingError } from "@/lib/errors";

const MIN_PASSWORD_LENGTH = 12;

/**
 * New-password form for `/reset/[token]` (docs/architecture/ops-console.md
 * §4.4): calls `POST /console/api/auth/reset-password` (unauthenticated, no
 * CSRF, IP rate-limited). On success redirects to `/login`; invalid/expired/
 * used tokens return 400 invalid_request and show the invalid-link copy.
 */
export function ResetPasswordForm({ token }: { token: string }) {
  const router = useRouter();
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [requestId, setRequestId] = useState<string | null>(null);
  const [invalidToken, setInvalidToken] = useState(false);
  const [succeeded, setSucceeded] = useState(false);

  const onSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) return;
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
    setSubmitting(true);
    setError(null);
    setRequestId(null);
    try {
      await requestJson("/auth/reset-password", {
        method: "POST",
        body: { token, new_password: password },
      });
      setSucceeded(true);
      router.replace("/login");
      router.refresh();
    } catch (err) {
      const info = userFacingError(err);
      setError(info.message);
      setRequestId(info.requestId);
      if (isApiError(err) && err.status === 400 && err.code === "invalid_request") {
        setInvalidToken(true);
      }
      setSubmitting(false);
    }
  };

  if (invalidToken) {
    return (
      <Card className="w-full">
        <Card.Header>
          <Card.Title className="text-xl">重置密码</Card.Title>
        </Card.Header>
        <Card.Content className="flex flex-col gap-3">
          <Alert status="danger" role="alert">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>重置链接无效或已过期</Alert.Title>
              <Alert.Description>请联系平台管理员重新生成重置链接。</Alert.Description>
            </Alert.Content>
          </Alert>
          <Link href="/login" className="text-sm font-medium text-accent underline-offset-4 hover:underline">
            返回登录
          </Link>
        </Card.Content>
      </Card>
    );
  }

  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-xl">重置密码</Card.Title>
        <p className="text-sm leading-5 text-muted">设置新密码后，所有已登录会话将被注销，请重新登录。</p>
      </Card.Header>
      <Card.Content>
        <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
          <FormField
            label="新密码"
            name="new_password"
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
            label="确认新密码"
            name="confirm_password"
            type="password"
            autoComplete="new-password"
            placeholder="再次输入新密码"
            value={confirm}
            onValueChange={setConfirm}
            isRequired
            isDisabled={submitting}
          />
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
          <Button
            type="submit"
            fullWidth
            isPending={submitting}
            isDisabled={submitting || succeeded}
            className="mt-1"
          >
            {succeeded ? "已重置，正在前往登录…" : submitting ? "提交中…" : "重置密码"}
          </Button>
        </form>
      </Card.Content>
    </Card>
  );
}
