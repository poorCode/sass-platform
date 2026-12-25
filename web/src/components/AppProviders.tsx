"use client";

import type { ReactNode } from "react";
import { ToastProvider } from "@/components/ui";
import { ClientErrorReporter } from "@/components/ClientErrorReporter";

/**
 * Root client providers: the HeroUI Toast region (needed once for `toast()`
 * calls anywhere in the tree) and the global client-error reporter
 * (docs/operations/observability.md §6).
 */
export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <>
      {children}
      <ToastProvider placement="bottom end" />
      <ClientErrorReporter />
    </>
  );
}
