"use client";

import { useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { Button, cn } from "@heroui/react";
import { LogOutIcon } from "@/components/icons";
import { Spinner, ThemeToggle, showErrorToast } from "@/components/ui";
import { opsUserFacingError } from "@/lib/opsModel";
import { useOpsSession } from "./OpsSessionProvider";

const OPS_NAV = [
  { href: "/ops/models", label: "模型" },
  { href: "/ops/orgs", label: "Organization" },
  { href: "/ops/users", label: "用户" },
] as const;

function isActive(href: string, pathname: string): boolean {
  return pathname === href || pathname.startsWith(`${href}/`);
}

/**
 * Minimal ops console top bar (ops-console §5): brand, primary nav, current
 * ops user and logout. No tenant AppShell or sidebar.
 */
export function OpsTopBar() {
  const pathname = usePathname();
  const { session, logout } = useOpsSession();
  const [loggingOut, setLoggingOut] = useState(false);

  const onLogout = async () => {
    if (loggingOut) return;
    setLoggingOut(true);
    try {
      await logout();
    } catch (error) {
      const info = opsUserFacingError(error);
      showErrorToast(info.message, {
        description: info.requestId ? `request_id: ${info.requestId}` : undefined,
      });
    } finally {
      setLoggingOut(false);
    }
  };

  return (
    <header
      role="banner"
      className="sticky top-0 z-30 flex h-14 items-center justify-between gap-3 border-b border-separator bg-surface px-4 md:px-6"
    >
      <div className="flex min-w-0 items-center gap-4 md:gap-6">
        <Link
          href="/ops/models"
          className="flex shrink-0 items-center gap-2 rounded-lg outline-none focus-visible:ring-2 focus-visible:ring-focus"
        >
          <span className="flex size-7 items-center justify-center rounded-xl bg-foreground text-xs font-semibold text-surface">
            运
          </span>
          <span className="hidden text-sm font-semibold text-foreground sm:inline">
            模型开放平台
          </span>
          <span className="hidden text-xs font-medium text-muted sm:inline">运维后台</span>
        </Link>
        <nav aria-label="运维导航" className="flex items-center gap-1">
          {OPS_NAV.map((item) => {
            const active = isActive(item.href, pathname);
            return (
              <Link
                key={item.href}
                href={item.href}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "rounded-xl px-2.5 py-1.5 text-sm font-medium outline-none transition-colors",
                  "focus-visible:ring-2 focus-visible:ring-focus",
                  active ? "bg-default text-foreground" : "text-muted hover:bg-default hover:text-foreground",
                )}
              >
                {item.label}
              </Link>
            );
          })}
        </nav>
      </div>
      <div className="flex min-w-0 items-center gap-2">
        <span
          className="hidden max-w-[220px] truncate text-sm text-muted md:inline"
          title={session.user.email}
        >
          {session.user.email}
        </span>
        <ThemeToggle />
        <Button
          size="sm"
          variant="ghost"
          isDisabled={loggingOut}
          onPress={() => {
            void onLogout();
          }}
        >
          {loggingOut ? (
            <>
              <Spinner size="sm" label="退出中" />
              退出中…
            </>
          ) : (
            <>
              <LogOutIcon className="size-4" />
              退出登录
            </>
          )}
        </Button>
      </div>
    </header>
  );
}
