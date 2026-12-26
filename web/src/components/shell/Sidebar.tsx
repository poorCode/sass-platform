"use client";

import type React from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import { Chip, Dropdown, Label, cn } from "@heroui/react";
import { BuildingIcon, InfoIcon, LogOutIcon, SettingsIcon, SwapIcon } from "@/components/icons";
import { InitialsAvatar, showErrorToast } from "@/components/ui";
import { describeActionError, useSession } from "@/components/session/SessionProvider";
import { formatRole } from "@/lib/format";
import { hasSupportEntry, supportHref, type SupportConfig } from "@/lib/support";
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
  /** Current Organization name shown below the user's name. */
  orgName?: string;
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
  onAction,
}: {
  item: LinkRoute | ActionRoute;
  active: boolean;
  onNavigate?: () => void;
  onAction?: (item: ActionRoute) => void;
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
        if (onAction) {
          onAction(item);
        } else {
          item.onSelect();
        }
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
  onAction,
}: {
  ariaLabel: string;
  routes: readonly (LinkRoute | ActionRoute)[];
  pathname: string;
  onNavigate?: () => void;
  onAction?: (item: ActionRoute) => void;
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
              onAction={onAction}
            />
          </li>
        ))}
      </ul>
    </nav>
  );
}

/**
 * Sidebar User Block: initials avatar + name + role badge + current
 * Organization, opening a Dropdown with the other organizations (switch),
 * 成员与设置 (/members) and 退出登录 (docs/architecture/console-ia.md §3).
 */
function UserBlock({ user, onNavigate }: { user: UserBlockUser; onNavigate?: () => void }) {
  const { session, switchOrg, logout } = useSession();

  const onAction = (key: React.Key) => {
    const action = String(key);
    if (action === "members") {
      onNavigate?.();
      return;
    }
    if (action === "logout") {
      onNavigate?.();
      void logout().catch((error: unknown) => {
        showErrorToast("退出登录失败", { description: describeActionError(error) });
      });
      return;
    }
    if (action.startsWith("org:")) {
      const orgId = action.slice(4);
      onNavigate?.();
      void switchOrg(orgId).catch((error: unknown) => {
        showErrorToast("切换组织失败", { description: describeActionError(error) });
      });
    }
  };

  return (
    <div className="shrink-0 px-3 pt-2 pb-2">
      <Dropdown>
        <Dropdown.Trigger className="flex h-auto w-full items-center justify-start gap-3 rounded-2xl px-2 py-1.5 text-left font-normal text-foreground outline-none transition-colors hover:bg-default focus-visible:ring-2 focus-visible:ring-focus focus-visible:ring-offset-2 focus-visible:ring-offset-background">
          <InitialsAvatar initials={user.initials} />
          <span className="min-w-0 flex-1">
            <span className="block truncate text-sm font-medium leading-5 text-foreground">
              {user.name}
            </span>
            <span className="flex items-center gap-1.5">
              <span className="truncate text-xs font-medium leading-4 text-muted">
                {user.role}
              </span>
              {user.orgName ? (
                <span className="flex min-w-0 items-center gap-1 text-xs leading-4 text-muted">
                  <span aria-hidden="true">·</span>
                  <BuildingIcon className="size-3 shrink-0" />
                  <span className="truncate">{user.orgName}</span>
                </span>
              ) : null}
            </span>
          </span>
        </Dropdown.Trigger>
        <Dropdown.Popover placement="right bottom">
          <Dropdown.Menu onAction={onAction} aria-label="账户菜单">
            {session.orgs
              .filter((org) => org.id !== session.current_org.id)
              .map((org) => (
                <Dropdown.Item
                  key={`org:${org.id}`}
                  id={`org:${org.id}`}
                  textValue={`切换组织 ${org.name}`}
                >
                  <SwapIcon className="size-4 text-muted" />
                  <Label>
                    切换组织 · {org.name}（{formatRole(org.role)}）
                  </Label>
                </Dropdown.Item>
              ))}
            <Dropdown.Item id="members" textValue="成员与设置">
              <SettingsIcon className="size-4 text-muted" />
              <Label>成员与设置</Label>
            </Dropdown.Item>
            <Dropdown.Item id="logout" textValue="退出登录" variant="danger">
              <LogOutIcon className="size-4" />
              <Label>退出登录</Label>
            </Dropdown.Item>
          </Dropdown.Menu>
        </Dropdown.Popover>
      </Dropdown>
    </div>
  );
}

/**
 * 「需要帮助？」 footer entry (observability.md §7.4): a mailto: link with a
 * pre-filled subject (includes the request id when known) or the configured
 * support page link. Hidden when neither SUPPORT_EMAIL nor SUPPORT_LINK is set.
 */
function SupportRow({ support }: { support?: SupportConfig }) {
  if (!hasSupportEntry(support)) {
    return null;
  }
  const target = supportHref(support);
  if (!target) {
    return null;
  }
  return (
    <a
      href={target.href}
      {...(target.external ? { target: "_blank", rel: "noopener noreferrer" } : {})}
      className={cn(ROW_CLASS, "mt-0.5")}
    >
      <span className="flex size-4 shrink-0 items-center justify-center text-muted">
        <InfoIcon />
      </span>
      <span className="truncate">需要帮助？</span>
    </a>
  );
}

/**
 * Sidebar: user block, main navigation group, and the footer group pinned to
 * the bottom. Everything navigational is derived from the Route Config.
 * Shared by the desktop sidebar and the mobile navigation sheet.
 */
export function Sidebar({
  user,
  onNavigate,
  support,
}: {
  user?: UserBlockUser;
  onNavigate?: () => void;
  /** Support entry config (SUPPORT_EMAIL / SUPPORT_LINK); hidden when unset. */
  support?: SupportConfig;
}) {
  const { session, logout } = useSession();
  const pathname = usePathname();
  const mainRoutes = routesInGroup("main");
  const footerRoutes = routesInGroup("footer");
  const effectiveUser: UserBlockUser = user ?? {
    initials: session.user.email.slice(0, 1).toUpperCase(),
    name: session.user.email,
    role: formatRole(session.role),
    orgName: session.current_org.name,
  };

  const onAction = (item: ActionRoute) => {
    if (item.id === "logout") {
      void logout().catch((error: unknown) => {
        showErrorToast("退出登录失败", { description: describeActionError(error) });
      });
      return;
    }
    item.onSelect();
  };

  return (
    <div className="flex h-full w-full flex-col">
      <UserBlock user={effectiveUser} onNavigate={onNavigate} />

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
            onAction={onAction}
          />
          <SupportRow support={support} />
        </div>
      ) : null}
    </div>
  );
}
