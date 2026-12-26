import type { Metadata } from "next";
import Link from "next/link";
import { Alert, Card } from "@heroui/react";
import { InviteAccept } from "./InviteAccept";
import { formatRole, formatTime } from "@/lib/format";
import { optionalSession, serverApiFetch } from "@/lib/session";
import type { InvitationPreview } from "@/lib/authApi";

export const metadata: Metadata = {
  title: "接受邀请",
};

// Request-time page: route params, session cookie and the invitation preview
// are read on every request, so navigation blocks. A layout's `instant = false`
// does not cover child pages; opt this segment out of instant-navigation
// validation itself.
export const instant = false;

type InvitePageProps = {
  params: Promise<{ token: string }>;
};

async function loadPreview(token: string): Promise<InvitationPreview | null> {
  try {
    return await serverApiFetch<InvitationPreview>(
      `/auth/invitations/${encodeURIComponent(token)}`,
    );
  } catch {
    return null;
  }
}

function StatusCard({
  title,
  description,
  tone = "default",
}: {
  title: string;
  description: string;
  tone?: "default" | "danger" | "warning";
}) {
  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-xl">邀请</Card.Title>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        <Alert status={tone}>
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Title>{title}</Alert.Title>
            <Alert.Description>{description}</Alert.Description>
          </Alert.Content>
        </Alert>
        <Link href="/login" className="text-sm font-medium text-accent underline-offset-4 hover:underline">
          前往登录
        </Link>
      </Card.Content>
    </Card>
  );
}

/**
 * `/invite/[token]` (docs/architecture/console-ia.md §5.8): validates the
 * invitation token on the server, then renders either a status view
 * (invalid / expired / revoked / accepted) or the accept flow — new accounts
 * set a password and are logged in; existing accounts log in first and the
 * invitation is accepted on return to this page.
 */
export default async function InvitePage({ params }: InvitePageProps) {
  const { token } = await params;
  const preview = await loadPreview(token);

  if (!preview) {
    return (
      <StatusCard
        tone="danger"
        title="无法加载邀请信息"
        description="服务暂时不可用，请稍后重试。"
      />
    );
  }

  if (preview.status === "invalid") {
    return (
      <StatusCard
        tone="danger"
        title="邀请链接无效"
        description="该邀请链接不存在或格式有误，请联系邀请你的组织管理员。"
      />
    );
  }
  if (preview.status === "expired") {
    return (
      <StatusCard
        tone="warning"
        title="邀请已过期"
        description="该邀请已超过有效期，请联系邀请你的组织管理员重新发送邀请。"
      />
    );
  }
  if (preview.status === "revoked") {
    return (
      <StatusCard
        tone="warning"
        title="邀请已被撤销"
        description="该邀请已被撤销，请联系邀请你的组织管理员重新发送邀请。"
      />
    );
  }
  if (preview.status === "accepted") {
    return (
      <StatusCard
        tone="default"
        title="邀请已被接受"
        description="该邀请已经使用过了。如果你已有账号，请直接登录。"
      />
    );
  }

  const session = await optionalSession();
  const loggedInEmail = session?.user.email.toLowerCase() ?? null;
  const invitedEmail = preview.email.toLowerCase();
  const loggedInAsInvitee = loggedInEmail !== null && loggedInEmail === invitedEmail;

  return (
    <InviteAccept
      token={token}
      preview={preview}
      loggedInEmail={loggedInEmail}
      loggedInAsInvitee={loggedInAsInvitee}
      orgName={preview.org_name || "组织"}
      roleLabel={formatRole(preview.role)}
      expiresLabel={preview.expires_at ? formatTime(preview.expires_at) : ""}
    />
  );
}
