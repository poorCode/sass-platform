"use client";

import type { ReactNode } from "react";
import { AlertDialog as HeroAlertDialog, Button } from "@heroui/react";

export type AlertDialogStatus = "default" | "accent" | "success" | "warning" | "danger";

export type AlertDialogProps = {
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  title: ReactNode;
  children?: ReactNode;
  /** Confirm button label. */
  confirmLabel: string;
  /** Cancel button label (default 取消). */
  cancelLabel?: string;
  /** Confirm button colour: `danger` for irreversible actions. */
  confirmVariant?: "danger" | "primary";
  status?: AlertDialogStatus;
  /**
   * Called when the confirm button is pressed. The dialog closes itself when
   * the returned promise resolves; a rejection keeps it open (the caller
   * surfaces the error).
   */
  onConfirm: () => void | Promise<void>;
  /** When true the dialog cannot be dismissed by Escape / outside click. */
  isDismissDisabled?: boolean;
  className?: string;
};

/**
 * Console danger/confirmation dialog primitive wrapping HeroUI v3
 * `AlertDialog`: explicit confirm/cancel actions, non-dismissable by default
 * (docs/architecture/console-ia.md §6, §7). The confirm button shows a
 * pending state until `onConfirm` resolves.
 */
export function AlertDialog({
  isOpen,
  onOpenChange,
  title,
  children,
  confirmLabel,
  cancelLabel = "取消",
  confirmVariant = "danger",
  status = "danger",
  onConfirm,
  isDismissDisabled = true,
  className,
}: AlertDialogProps) {
  return (
    <HeroAlertDialog.Backdrop
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      isKeyboardDismissDisabled={isDismissDisabled}
      isDismissable={!isDismissDisabled}
    >
      <HeroAlertDialog.Container>
        <HeroAlertDialog.Dialog className={className ?? "sm:max-w-[400px]"}>
          <HeroAlertDialog.Header>
            <HeroAlertDialog.Icon status={status} />
            <HeroAlertDialog.Heading>{title}</HeroAlertDialog.Heading>
          </HeroAlertDialog.Header>
          {children ? <HeroAlertDialog.Body>{children}</HeroAlertDialog.Body> : null}
          <HeroAlertDialog.Footer>
            <Button slot="close" variant="tertiary">
              {cancelLabel}
            </Button>
            <Button
              variant={confirmVariant}
              onPress={() => {
                void Promise.resolve(onConfirm()).then(
                  () => onOpenChange(false),
                  () => {},
                );
              }}
            >
              {confirmLabel}
            </Button>
          </HeroAlertDialog.Footer>
        </HeroAlertDialog.Dialog>
      </HeroAlertDialog.Container>
    </HeroAlertDialog.Backdrop>
  );
}
