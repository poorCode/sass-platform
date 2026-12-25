"use client";

import { Toast as HeroToast, toast } from "@heroui/react";

/**
 * Toast primitive (docs/architecture/console-ia.md §6): HeroUI v3 `Toast`
 * needs a single `Toast.Provider` mounted in the app tree (rendered by
 * `AppProviders`). Call sites use `showToast` or HeroUI's `toast` helpers —
 * success/error helpers here centralise the Chinese defaults.
 */

export type ToastPlacement = "top start" | "top" | "top end" | "bottom start" | "bottom" | "bottom end";

/** Mount once near the root of the app (renders the toast region). */
export function ToastProvider({ placement = "bottom end" }: { placement?: ToastPlacement }) {
  return <HeroToast.Provider placement={placement} />;
}

export type ToastOptions = {
  description?: string;
};

export function showToast(message: string, options: ToastOptions = {}) {
  return toast(message, { description: options.description, variant: "default" });
}

export function showSuccessToast(message: string, options: ToastOptions = {}) {
  return toast.success(message, { description: options.description });
}

export function showErrorToast(message: string, options: ToastOptions = {}) {
  return toast.danger(message, { description: options.description });
}

export function showInfoToast(message: string, options: ToastOptions = {}) {
  return toast.info(message, { description: options.description });
}

export function showWarningToast(message: string, options: ToastOptions = {}) {
  return toast.warning(message, { description: options.description });
}

export { toast };
