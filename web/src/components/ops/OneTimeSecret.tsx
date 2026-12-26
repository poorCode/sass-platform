import { Alert } from "@heroui/react";
import { CopyButton } from "@/components/ui";

/**
 * One-time secret display (invite link + token, reset link + token):
 * shown once after an ops write, with copy buttons and a warning to deliver
 * it offline (ops-console §4.2, §5).
 */
export function OneTimeSecret({
  title,
  linkLabel,
  link,
  tokenLabel = "一次性令牌",
  token,
  note,
}: {
  title: string;
  linkLabel: string;
  link: string;
  tokenLabel?: string;
  token: string;
  note: string;
}) {
  return (
    <div className="flex flex-col gap-3" data-slot="one-time-secret">
      <Alert status="warning">
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>{title}</Alert.Title>
          <Alert.Description>{note}</Alert.Description>
        </Alert.Content>
      </Alert>
      <div className="flex flex-col gap-1.5">
        <span className="text-xs font-medium text-muted">{linkLabel}</span>
        <div className="flex items-start gap-2">
          <code
            data-testid="one-time-link"
            className="min-w-0 flex-1 select-all break-all rounded-lg border border-separator bg-surface px-2.5 py-1.5 font-mono text-xs leading-5 text-foreground"
          >
            {link}
          </code>
          <CopyButton value={link} copyLabel={`复制${linkLabel}`} variant="tertiary" />
        </div>
      </div>
      <div className="flex flex-col gap-1.5">
        <span className="text-xs font-medium text-muted">{tokenLabel}</span>
        <div className="flex items-start gap-2">
          <code
            data-testid="one-time-token"
            className="min-w-0 flex-1 select-all break-all rounded-lg border border-separator bg-surface px-2.5 py-1.5 font-mono text-xs leading-5 text-foreground"
          >
            {token}
          </code>
          <CopyButton value={token} copyLabel={`复制${tokenLabel}`} variant="tertiary" />
        </div>
      </div>
    </div>
  );
}
