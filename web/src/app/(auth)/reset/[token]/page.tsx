import type { Metadata } from "next";
import Link from "next/link";
import { Alert, Card } from "@heroui/react";
import { ResetPasswordForm } from "./ResetPasswordForm";
import { serverApiFetch } from "@/lib/session";
import type { ResetTokenValidation } from "@/lib/authApi";

export const metadata: Metadata = {
  title: "重置密码",
};

// Request-time page: route params and token validation are read on every
// request, so navigation blocks. A layout's `instant = false` does not cover
// child pages; opt this segment out of instant-navigation validation itself.
export const instant = false;

type ResetPageProps = {
  params: Promise<{ token: string }>;
};

async function validateToken(token: string): Promise<boolean | null> {
  try {
    const result = await serverApiFetch<ResetTokenValidation>(
      `/auth/reset-password/${encodeURIComponent(token)}`,
    );
    return Boolean(result?.valid);
  } catch {
    return null;
  }
}

function InvalidCard({ unavailable }: { unavailable: boolean }) {
  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-xl">重置密码</Card.Title>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        <Alert status={unavailable ? "warning" : "danger"} role="alert">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Title>
              {unavailable ? "暂时无法校验重置链接" : "重置链接无效或已过期"}
            </Alert.Title>
            <Alert.Description>
              {unavailable
                ? "服务暂时不可用，请稍后重试。"
                : "该重置链接无效、已过期或已被使用。请联系平台管理员重新生成。"}
            </Alert.Description>
          </Alert.Content>
        </Alert>
        <Link href="/login" className="text-sm font-medium text-accent underline-offset-4 hover:underline">
          返回登录
        </Link>
      </Card.Content>
    </Card>
  );
}

/**
 * `/reset/[token]` (docs/architecture/ops-console.md §4.4): validates the
 * one-time reset token on the server, then renders the new-password form or
 * the invalid/expired status view. Valid, expired, used and unknown tokens
 * all report `valid: false` (no token-state distinction).
 */
export default async function ResetPage({ params }: ResetPageProps) {
  const { token } = await params;
  const valid = await validateToken(token);
  if (valid === null) {
    return <InvalidCard unavailable />;
  }
  if (!valid) {
    return <InvalidCard unavailable={false} />;
  }
  return <ResetPasswordForm token={token} />;
}
