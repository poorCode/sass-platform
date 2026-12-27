"use client";

import type React from "react";
import { Suspense } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { Button, Label, ListBox, Select } from "@heroui/react";
import { MenuIcon, PanelLeftIcon } from "@/components/icons";
import { ThemeToggle } from "@/components/ui";
import { getPageTitle } from "@/lib/routes";
import type { ProjectSummary } from "@/lib/sessionModel";
import { resolveProjectId } from "@/lib/sessionModel";
import { withProjectParam } from "@/lib/query";

type AppHeaderProps = {
  pathname: string;
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  onOpenMobileNav: () => void;
  /** Projects of the current Organization (for the header project selector). */
  projects?: readonly ProjectSummary[];
};

/** Routes whose data is scoped by the `?project=` context (console-ia §3). */
export const PROJECT_SCOPED_ROUTES = ["/keys", "/usage", "/logs"] as const;

/**
 * Whether the header project selector is shown on a pathname. Matches the
 * route itself and its descendants (e.g. `/keys/...`), never `/keys-archive`.
 */
export function showsProjectSelector(pathname: string): boolean {
  return PROJECT_SCOPED_ROUTES.some(
    (route) => pathname === route || pathname.startsWith(`${route}/`),
  );
}

/**
 * Project selector shown on `/keys`, `/usage` and `/logs`: writes the chosen
 * project to `?project=` (the URL drives server-side fetching) and shows a
 * disabled "暂无项目" state when the Organization has no active project.
 */
function ProjectSelector({
  projects,
  pathname,
  currentProjectId,
}: {
  projects: readonly ProjectSummary[];
  pathname: string;
  currentProjectId: string | undefined;
}) {
  const router = useRouter();
  const searchParams = useSearchParams();
  const active = projects.filter((project) => project.status === "active");
  const disabled = active.length === 0;

  const onSelectionChange = (key: React.Key | null) => {
    if (key === null) return;
    const next = withProjectParam(searchParams.toString(), String(key));
    router.push(`${pathname}${next}`);
  };

  return (
    <Select
      className="w-[220px] max-w-[46vw]"
      aria-label="当前项目"
      placeholder={disabled ? "暂无项目" : "选择项目"}
      isDisabled={disabled}
      selectedKey={disabled ? null : (currentProjectId ?? null)}
      onSelectionChange={onSelectionChange}
    >
      <Label className="sr-only">当前项目</Label>
      <Select.Trigger>
        <Select.Value />
        <Select.Indicator />
      </Select.Trigger>
      <Select.Popover>
        <ListBox aria-label="项目列表">
          {active.map((project) => (
            <ListBox.Item key={project.id} id={project.id} textValue={project.name}>
              {project.name}
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

/**
 * 64px sticky header: sidebar toggle (desktop) / mobile menu button and the
 * per-route `h1` on the left; the Project selector on `/keys`, `/usage` and
 * `/logs` on the right (docs/architecture/console-ia.md §3).
 */
export function AppHeader({
  pathname,
  sidebarCollapsed,
  onToggleSidebar,
  onOpenMobileNav,
  projects = [],
}: AppHeaderProps) {
  const showProject = showsProjectSelector(pathname);

  return (
    <header className="sticky top-0 z-30 flex h-16 shrink-0 items-center justify-between gap-2 bg-background pl-2 pr-6 md:pl-4">
      <div className="flex min-w-0 items-center gap-2.5 md:gap-4">
        <Button
          isIconOnly
          size="sm"
          variant="ghost"
          aria-label="切换侧边栏"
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
          aria-label="打开导航"
          onPress={onOpenMobileNav}
          className="shrink-0 md:hidden [&>svg]:size-4"
        >
          <MenuIcon />
        </Button>
        <h1 className="min-w-0 truncate pr-6 text-xl font-semibold leading-7 text-foreground md:pr-0">
          {getPageTitle(pathname)}
        </h1>
      </div>
      <div className="flex min-w-0 items-center gap-2">
        {showProject ? (
          <Suspense fallback={null}>
            <ProjectSelectorWithQuery projects={projects} pathname={pathname} />
          </Suspense>
        ) : null}
        <ThemeToggle />
      </div>
    </header>
  );
}

/** Resolves the `?project=` selection from the URL and renders the selector. */
function ProjectSelectorWithQuery({
  projects,
  pathname,
}: {
  projects: readonly ProjectSummary[];
  pathname: string;
}) {
  const searchParams = useSearchParams();
  const selected = resolveProjectId(projects, searchParams.get("project"));
  return (
    <ProjectSelector projects={projects} pathname={pathname} currentProjectId={selected} />
  );
}
