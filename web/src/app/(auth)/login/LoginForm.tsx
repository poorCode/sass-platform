"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Alert, Button, Card } from "@heroui/react";
import { FormField } from "@/components/ui";
import { isApiError, requestJson } from "@/lib/api";
import { retryAfterSeconds, userFacingError } from "@/lib/errors";

type LoginFormProps = {
  /** Optional same-origin path to return to after login (e.g. `/invite/<token>`). */
  next: string | null;
};

type LoginResponse = {
  csrf_token: string;
  current_org_id: string;
};

/**
 * `/login` form (docs/architecture/console-ia.md §5.8):
 * - unified error copy "邮箱或密码错误" for 401 invalid_credentials;
 * - 429 too_many_attempts shows a Retry-After countdown and disables submit;
 * - no "forgot password" entry (v1 has none; #8);
 * - successful login lands on `/` (or a same-origin `next` path).
 */
export function LoginForm({ next }: LoginFormProps) {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [requestId, setRequestId] = useState<string | null>(null);
  const [retryAt, setRetryAt] = useState<number | null>(null);
  // Initialised to 0 (not Date.now()) so prerendering the client shell stays
  // deterministic; the click handler and countdown interval set the real time.
  const [now, setNow] = useState<number>(0);

  const remaining = retryAt === null ? 0 : Math.max(0, Math.ceil((retryAt - now) / 1000));
  const locked = retryAt !== null && remaining > 0;

  useEffect(() => {
    if (retryAt === null) return;
    const timer = setInterval(() => setNow(Date.now()), 250);
    return () => clearInterval(timer);
  }, [retryAt]);

  const onSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting || locked) return;
    if (!email.trim() || !password) {
      setError("请输入邮箱和密码");
      setRequestId(null);
      return;
    }
    setSubmitting(true);
    setError(null);
    setRequestId(null);
    try {
      await requestJson<LoginResponse>("/auth/login", {
        method: "POST",
        body: { email: email.trim(), password },
      });
      router.replace(next ?? "/");
      router.refresh();
    } catch (err) {
      const info = userFacingError(err);
      setError(info.message);
      setRequestId(info.requestId);
      if (isApiError(err) && err.status === 429) {
        const seconds = err.retryAfter ?? retryAfterSeconds(null) ?? 30;
        setNow(Date.now());
        setRetryAt(Date.now() + seconds * 1000);
      }
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-xl">登录</Card.Title>
        <p className="text-sm leading-5 text-muted">使用邀请注册的邮箱和密码登录控制台。</p>
      </Card.Header>
      <Card.Content>
        <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
          <FormField
            label="邮箱"
            name="email"
            type="email"
            autoComplete="username"
            placeholder="you@example.com"
            value={email}
            onValueChange={setEmail}
            isRequired
            isDisabled={submitting || locked}
          />
          <FormField
            label="密码"
            name="password"
            type="password"
            autoComplete="current-password"
            placeholder="请输入密码"
            value={password}
            onValueChange={setPassword}
            isRequired
            isDisabled={submitting || locked}
          />
          {error ? (
            <Alert status={locked ? "warning" : "danger"} role="alert">
              <Alert.Indicator />
              <Alert.Content>
                <Alert.Title>
                  {locked ? `${error}（${remaining} 秒后可重试）` : error}
                </Alert.Title>
                {requestId && !locked ? (
                  <Alert.Description>request_id: {requestId}</Alert.Description>
                ) : null}
              </Alert.Content>
            </Alert>
          ) : null}
          <Button
            type="submit"
            fullWidth
            isPending={submitting}
            isDisabled={submitting || locked}
            className="mt-1"
          >
            {locked ? `请等待 ${remaining} 秒` : submitting ? "登录中…" : "登录"}
          </Button>
        </form>
      </Card.Content>
    </Card>
  );
}
