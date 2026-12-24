"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { Chip, cn } from "@heroui/react";
import { InitialsAvatar } from "@/components/ui";
import {
  isNavItemActive,
  routesInGroup,
  type ActionRoute,
  type LinkRoute,
} from "@/lib/routes";

/** Identity rendered by the Sidebar User Block. */
export type UserBlockUser = {
  initials: string;
  name: string;
  role: string;
};

/** Neutral default identity shown when no `user` prop is supplied. */
export const TEMPLATE_USER: UserBlockUser = {
  initials: "U",
  name: "User",
  role: "Admin",
};

const ROW_CLASS = cn(
  "flex h-9 w-full items-center gap-3 rounded-2xl px-2.5 text-sm font-medium text-foreground outline-none transition-colors",
  "hover:bg-default",
  "focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-background",
);

function NavRowContent({
  item,
  active,
}: {
  item: LinkRoute | ActionRoute;
  active: boolean;
}) {
  const Icon = item.icon;
  return (
    <>
      <span
        className={cn(
          "flex size-4 shrink-0 items-center justify-center",
          active ? "text-foreground" : "text-muted",
        )}
      >
        <Icon />
      </span>
      <span className="truncate">{item.label}</span>
      {item.badge ? (
        <Chip color="success" size="sm" variant="soft" className="ml-auto">
          {item.badge}
        </Chip>
      ) : null}
    </>
  );
}

function NavRow({
  item,
  active,
  onNavigate,
}: {
  item: LinkRoute | ActionRoute;
  active: boolean;
  onNavigate?: () => void;
}) {
  if (item.href !== undefined) {
    return (
      <Link
        href={item.href}
        aria-current={active ? "page" : undefined}
        data-current={active ? "true" : undefined}
        onClick={onNavigate}
        className={cn(ROW_CLASS, active && "bg-default")}
      >
        <NavRowContent item={item} active={active} />
      </Link>
    );
  }

  // Footer action item without an href: rendered as a button invoking onSelect.
  return (
    <button
      type="button"
      onClick={() => {
        item.onSelect();
        onNavigate?.();
      }}
      className={ROW_CLASS}
    >
      <NavRowContent item={item} active={false} />
    </button>
  );
}

function NavGroup({
  ariaLabel,
  routes,
  pathname,
  onNavigate,
}: {
  ariaLabel: string;
  routes: readonly (LinkRoute | ActionRoute)[];
  pathname: string;
  onNavigate?: () => void;
}) {
  return (
    <nav aria-label={ariaLabel}>
      <ul className="flex flex-col gap-0.5">
        {routes.map((item) => (
          <li key={item.id}>
            <NavRow
              item={item}
              active={isNavItemActive(item.href, pathname)}
              onNavigate={onNavigate}
            />
          </li>
        ))}
      </ul>
    </nav>
  );
}

/**
 * Sidebar: user block, main navigation group, and the optional footer group
 * pinned to the bottom. Everything navigational is derived from the Route
 * Config. Shared by the desktop sidebar and the mobile navigation sheet.
 */
export function Sidebar({
  user = TEMPLATE_USER,
  onNavigate,
}: {
  user?: UserBlockUser;
  onNavigate?: () => void;
}) {
  const pathname = usePathname();
  const mainRoutes = routesInGroup("main");
  const footerRoutes = routesInGroup("footer");

  return (
    <div className="flex h-full w-full flex-col">
      {/* User Block — plain, not clickable. */}
      <div className="flex h-[68px] shrink-0 items-center gap-3 px-5 pt-2">
        <InitialsAvatar initials={user.initials} />
        <div className="min-w-0">
          <div className="truncate text-sm font-medium leading-5 text-foreground">
            {user.name}
          </div>
          <div className="truncate text-xs font-medium leading-4 text-muted">
            {user.role}
          </div>
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-3">
        <NavGroup
          ariaLabel="主导航"
          routes={mainRoutes}
          pathname={pathname}
          onNavigate={onNavigate}
        />
      </div>

      {footerRoutes.length > 0 ? (
        <div className="shrink-0 px-3 pb-4 pt-2">
          <NavGroup
            ariaLabel="Account"
            routes={footerRoutes}
            pathname={pathname}
            onNavigate={onNavigate}
          />
        </div>
      ) : null}
    </div>
  );
}