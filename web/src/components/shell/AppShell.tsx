"use client";

import { useEffect, useState, type ReactNode } from "react";
import { usePathname } from "next/navigation";
import { Sheet, cn } from "@heroui/react";
import { AppHeader } from "@/components/shell/AppHeader";
import { Sidebar, type UserBlockUser } from "@/components/shell/Sidebar";
import type { ProjectSummary } from "@/lib/sessionModel";
import type { SupportConfig } from "@/lib/support";

export type { UserBlockUser };

/**
 * Shared app shell: 240px desktop sidebar (off-canvas collapsible), 64px
 * sticky header, and the main content column. Below 768px the sidebar is hidden
 * and navigation moves into a 312px left sheet. The Sidebar User Block and
 * header Project selector read the session context provided by the `(app)`
 * layout (docs/architecture/console-ia.md §3).
 */
export function AppShell({
  children,
  user,
  projects = [],
  support,
}: {
  children: ReactNode;
  user?: UserBlockUser;
  projects?: readonly ProjectSummary[];
  /** Support entry config passed through to the Sidebar footer. */
  support?: SupportConfig;
}) {
  const pathname = usePathname();
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  // Close the mobile drawer on Escape immediately, even before focus has
  // moved into the sheet (React Aria defers autofocus until the enter
  // animation settles).
  useEffect(() => {
    if (!mobileNavOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        setMobileNavOpen(false);
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [mobileNavOpen]);

  return (
    <div className="min-h-screen bg-background">
      <aside
        aria-label="侧边栏"
        inert={sidebarCollapsed}
        className={cn(
          // The 1px hairline is a pseudo-element so the inner width stays 240px
          // (nav rows are 216px wide with 12px margins).
          "fixed inset-y-0 left-0 z-40 hidden w-60 flex-col bg-background transition-transform duration-200 ease-out md:flex",
          "after:pointer-events-none after:absolute after:inset-y-0 after:right-0 after:w-px after:bg-separator after:content-['']",
          sidebarCollapsed && "-translate-x-full",
        )}
      >
        <Sidebar user={user} support={support} />
      </aside>

      <Sheet
        isOpen={mobileNavOpen}
        onOpenChange={setMobileNavOpen}
        placement="left"
      >
        <Sheet.Backdrop variant="blur">
          <Sheet.Content className="w-[312px] max-w-none">
            <Sheet.Dialog
              aria-label="导航"
              className="h-full w-full rounded-none p-0 shadow-none"
            >
              <Sidebar
                user={user}
                support={support}
                onNavigate={() => setMobileNavOpen(false)}
              />
            </Sheet.Dialog>
          </Sheet.Content>
        </Sheet.Backdrop>
      </Sheet>

      <div
        className={cn(
          "flex min-h-screen flex-col transition-[margin-left] duration-200 ease-out",
          sidebarCollapsed ? "md:ml-0" : "md:ml-60",
        )}
      >
        <AppHeader
          pathname={pathname}
          sidebarCollapsed={sidebarCollapsed}
          onToggleSidebar={() => setSidebarCollapsed((collapsed) => !collapsed)}
          onOpenMobileNav={() => setMobileNavOpen(true)}
          projects={projects}
        />
        <main className="flex-1">{children}</main>
      </div>
    </div>
  );
}
