"use client";

import type { ReactNode } from "react";
import { Modal as HeroModal } from "@heroui/react";

export type ModalProps = {
  /** Controlled open state (`onOpenChange` receives the requested state). */
  isOpen: boolean;
  onOpenChange: (isOpen: boolean) => void;
  /** Accessible dialog title (also rendered as the heading). */
  title: ReactNode;
  /** Optional supporting copy under the title. */
  description?: ReactNode;
  children?: ReactNode;
  /** Footer actions, typically `<Button slot="close">取消</Button>` + primary action. */
  footer?: ReactNode;
  /** Max width class for the dialog (e.g. "sm:max-w-[480px]"). */
  className?: string;
  /** Optional icon rendered in the header icon slot. */
  icon?: ReactNode;
  /** Whether clicking the backdrop / pressing Escape closes the modal. */
  isDismissable?: boolean;
  /** Close button accessible label (Chinese by default). */
  closeLabel?: string;
};

/**
 * Console Modal primitive: wraps HeroUI v3 `Modal` as a controlled dialog
 * with a Chinese close trigger, heading and optional footer
 * (docs/architecture/console-ia.md §6).
 */
export function Modal({
  isOpen,
  onOpenChange,
  title,
  description,
  children,
  footer,
  className,
  icon,
  isDismissable = true,
  closeLabel = "关闭",
}: ModalProps) {
  return (
    <HeroModal.Backdrop isOpen={isOpen} onOpenChange={onOpenChange} isDismissable={isDismissable}>
      <HeroModal.Container>
        <HeroModal.Dialog className={className ?? "sm:max-w-[480px]"}>
          <HeroModal.CloseTrigger aria-label={closeLabel} />
          <HeroModal.Header>
            {icon ? <HeroModal.Icon className="bg-default text-foreground">{icon}</HeroModal.Icon> : null}
            <HeroModal.Heading>{title}</HeroModal.Heading>
            {description ? <p className="text-sm leading-5 text-muted">{description}</p> : null}
          </HeroModal.Header>
          <HeroModal.Body>{children}</HeroModal.Body>
          {footer ? <HeroModal.Footer>{footer}</HeroModal.Footer> : null}
        </HeroModal.Dialog>
      </HeroModal.Container>
    </HeroModal.Backdrop>
  );
}
