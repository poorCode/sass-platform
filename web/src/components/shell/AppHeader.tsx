"use client";

import { Button } from "@heroui/react";
import { MenuIcon, PanelLeftIcon } from "@/components/icons";
import { getPageTitle } from "@/lib/routes";

type AppHeaderProps = {
  pathname: string;
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  onOpenMobileNav: () => void;
};

/**
 * 64px sticky header: sidebar toggle (desktop) / mobile menu button and the
 * per-route `h1` on the left. Nothing else is rendered on the right.
 */
export function AppHeader({
  pathname,
  sidebarCollapsed,
  onToggleSidebar,
  onOpenMobileNav,
}: AppHeaderProps) {
  return (
    <header className="sticky top-0 z-30 flex h-16 shrink-0 items-center gap-2 bg-background pl-2 pr-6 md:pl-4">
      <div className="flex min-w-0 items-center gap-2.5 md:gap-4">
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label="Toggle sidebar"
          aria-expanded={!sidebarCollapsed}
          onPress={onToggleSidebar}
          className="hidden shrink-0 md:inline-flex [&>svg]:size-4"
        >
          <PanelLeftIcon />
        </Button>
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label="Open navigation"
          onPress={onOpenMobileNav}
          className="shrink-0 md:hidden [&>svg]:size-4"
        >
          <MenuIcon />
        </Button>
        <h1 className="min-w-0 truncate pr-6 text-xl font-semibold leading-7 text-foreground md:pr-0">
          {getPageTitle(pathname)}
        </h1>
      </div>
    </header>
  );
}