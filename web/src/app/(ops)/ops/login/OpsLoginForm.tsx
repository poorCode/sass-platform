"use client";

import { useEffect, useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Alert, Button, Card } from "@heroui/react";
import { FormField } from "@/components/ui";
import { isApiError } from "@/lib/errors";
import { opsRequestJson } from "@/lib/opsApi";
import { opsUserFacingError, type OpsSessionResponse } from "@/lib/opsModel";

/**
 * `/ops/login` form (ops-console §3.3, §5):
 * - unified credential error copy "邮箱或密码错误" for 401 invalid_credentials;
 * - 429 too_many_attempts shows a Retry-After countdown and disables submit;
 * - success lands on `/ops` (which redirects to the models list).
 */
export function OpsLoginForm() {
  const router = useRouter();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [requestId, setRequestId] = useState<string | null>(null);
  const [retryAt, setRetryAt] = useState<number | null>(null);
  // Initialised to 0 so prerendering the client shell stays deterministic.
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
      await opsRequestJson<OpsSessionResponse>("/auth/login", {
        method: "POST",
        body: { email: email.trim(), password },
      });
      router.replace("/ops");
      router.refresh();
    } catch (err) {
      const info = opsUserFacingError(err);
      setError(info.message);
      setRequestId(info.requestId);
      if (isApiError(err) && err.status === 429) {
        const seconds = err.retryAfter ?? 30;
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
        <p className="text-sm leading-5 text-muted">使用运维账号登录内部运维后台。</p>
      </Card.Header>
      <Card.Content>
        <form className="flex flex-col gap-4" onSubmit={onSubmit} noValidate>
          <FormField
            label="邮箱"
            name="email"
            type="email"
            autoComplete="username"
            placeholder="ops@example.com"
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
                  <Alert.Description>
                    <span className="inline-flex flex-wrap items-center gap-1.5">
                      <span>request_id:</span>
                      <code
                        className="select-all rounded bg-default px-1.5 py-0.5 font-mono text-xs text-foreground"
                        data-testid="request-id"
                      >
                        {requestId}
                      </code>
                    </span>
                  </Alert.Description>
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
