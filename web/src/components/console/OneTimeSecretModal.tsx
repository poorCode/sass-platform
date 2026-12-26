"use client";

import { useState } from "react";
import { Alert, Button, Checkbox } from "@heroui/react";
import { CopyButton, Modal, Spinner } from "@/components/ui";

export type OneTimeSecret = {
  title: string;
  /** Label above the secret, e.g. "API Key 明文". */
  label: string;
  secret: string;
  /** Extra one-time material shown below (e.g. invite link + token). */
  extra?: { label: string; value: string; copyLabel: string }[];
  note: string;
};

/**
 * One-time secret modal (console-ia §5.2, §5.6): displays a plaintext API Key
 * (create/rotate) or invite link + token (create/resend invitation) exactly
 * once, with copy buttons and a forced「我已保存」confirmation before the
 * dialog can be closed. Closing (only after confirming) clears the secret.
 */
export function OneTimeSecretModal({
  secret,
  onClose,
}: {
  secret: OneTimeSecret | null;
  onClose: () => void;
}) {
  // Each new secret mounts a fresh body (keyed by its content) so the forced
  // confirmation checkbox starts unchecked without reset effects.
  if (!secret) return null;
  return <OneTimeSecretBody key={`${secret.title}:${secret.secret}`} secret={secret} onClose={onClose} />;
}

function OneTimeSecretBody({
  secret,
  onClose,
}: {
  secret: OneTimeSecret;
  onClose: () => void;
}) {
  const [confirmed, setConfirmed] = useState(false);
  const [closing, setClosing] = useState(false);

  const finish = () => {
    if (!confirmed || closing) return;
    setClosing(true);
    onClose();
  };


  return (
    <Modal
      isOpen={secret !== null}
      onOpenChange={(open) => {
        // Closing is only possible via the confirmed「我已保存并关闭」button.
        if (!open && confirmed) finish();
      }}
      isDismissable={false}
      title={secret.title}
      description={secret.note}
      className="sm:max-w-[560px]"
      footer={
        <>
          <Button
            variant="primary"
            isDisabled={!confirmed || closing}
            onPress={finish}
            data-testid="secret-confirm-close"
          >
            {closing ? (
              <>
                <Spinner size="sm" label="关闭中" />
                关闭中…
              </>
            ) : (
              "我已保存并关闭"
            )}
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-4" data-slot="one-time-secret-modal">
          <Alert status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>仅显示这一次</Alert.Title>
              <Alert.Description>
                关闭后将无法再次查看完整内容，请立即复制并妥善保存。
              </Alert.Description>
            </Alert.Content>
          </Alert>
          <div className="flex flex-col gap-1.5">
            <span className="text-xs font-medium text-muted">{secret.label}</span>
            <div className="flex items-start gap-2">
              <code
                data-testid="one-time-secret"
                className="min-w-0 flex-1 select-all break-all rounded-lg border border-separator bg-surface px-2.5 py-1.5 font-mono text-xs leading-5 text-foreground"
              >
                {secret.secret}
              </code>
              <CopyButton value={secret.secret} copyLabel={`复制${secret.label}`} variant="tertiary" />
            </div>
          </div>
          {secret.extra?.map((item) => (
            <div key={item.label} className="flex flex-col gap-1.5">
              <span className="text-xs font-medium text-muted">{item.label}</span>
              <div className="flex items-start gap-2">
                <code
                  data-testid="one-time-extra"
                  className="min-w-0 flex-1 select-all break-all rounded-lg border border-separator bg-surface px-2.5 py-1.5 font-mono text-xs leading-5 text-foreground"
                >
                  {item.value}
                </code>
                <CopyButton value={item.value} copyLabel={item.copyLabel} variant="tertiary" />
              </div>
            </div>
          ))}
          <Checkbox
            id="one-time-secret-saved"
            isSelected={confirmed}
            onChange={(selected: boolean) => setConfirmed(selected)}
          >
            <Checkbox.Content>
              <Checkbox.Control>
                <Checkbox.Indicator />
              </Checkbox.Control>
              我已保存
            </Checkbox.Content>
          </Checkbox>
      </div>
    </Modal>
  );
}
