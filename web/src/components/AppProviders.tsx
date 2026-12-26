"use client";

import type { ReactNode } from "react";
import { I18nProvider } from "@heroui/react";
import { ToastProvider } from "@/components/ui";
import { ClientErrorReporter } from "@/components/ClientErrorReporter";

/**
 * Root client providers: the HeroUI Toast region (needed once for `toast()`
 * calls anywhere in the tree), the React Aria locale (the console is
 * Chinese-only, so date pickers/calendars render Chinese month/weekday labels
 * and 24-hour times) and the global client-error reporter
 * (docs/operations/observability.md §6).
 */
export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="zh-CN">
      {children}
      <ToastProvider placement="bottom end" />
      <ClientErrorReporter />
    </I18nProvider>
  );
}
