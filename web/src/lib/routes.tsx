import type { ComponentType } from "react";
import {
  BookIcon,
  ChartIcon,
  FolderIcon,
  HomeIcon,
  KeyIcon,
  ListIcon,
  LogOutIcon,
  TagIcon,
  UsersIcon,
  WalletIcon,
  type IconProps,
} from "@/components/icons";

/**
 * Route Config: the single declaration of every navigable route. The Sidebar
 * navigation, header page title, nav icons, badges and active state are all
 * derived from these entries — add a page by adding an entry here and the
 * matching `app/(app)/<route>/page.tsx` file.
 */

export type RouteIcon = ComponentType<IconProps>;

export type RouteGroup = "main" | "footer";

/** Shared fields for every Route Config entry. */
type RouteEntryBase = {
  /** Stable lookup key. */
  id: string;
  /** Visible sidebar label. */
  label: string;
  /** Header `h1` and metadata title for the route. */
  title: string;
  /** Nav icon component resolved from the entry itself (no label lookup). */
  icon: RouteIcon;
  /** Optional small chip shown at the trailing edge of the sidebar row. */
  badge?: string;
  group: RouteGroup;
};

/** A navigable link route: has a destination path. */
export type LinkRoute = RouteEntryBase & {
  /** Destination path; also used for active-state matching. */
  href: string;
  onSelect?: never;
};

/** A footer action route without an href: rendered as a button calling `onSelect`. */
export type ActionRoute = RouteEntryBase & {
  href?: undefined;
  /** Invoked when the sidebar action button is activated. */
  onSelect: () => void;
};

export type RouteEntry = LinkRoute | ActionRoute;

/**
 * Route Config entries (docs/architecture/console-ia.md §2): the main routes
 * plus the footer group (接入文档 link and the 退出登录 action). The logout
 * action's `onSelect` is wired by the Sidebar to the console session logout
 * (`POST /console/api/auth/logout` via the app shell).
 */
export const ROUTES: readonly RouteEntry[] = [
  {
    id: "overview",
    label: "概览",
    href: "/",
    title: "概览",
    icon: HomeIcon,
    group: "main",
  },
  {
    id: "keys",
    label: "API Key",
    href: "/keys",
    title: "API Key 管理",
    icon: KeyIcon,
    group: "main",
  },
  {
    id: "usage",
    label: "用量",
    href: "/usage",
    title: "用量查询",
    icon: ChartIcon,
    group: "main",
  },
  {
    id: "logs",
    label: "调用记录",
    href: "/logs",
    title: "调用记录",
    icon: ListIcon,
    group: "main",
  },
  {
    id: "projects",
    label: "项目",
    href: "/projects",
    title: "项目",
    icon: FolderIcon,
    group: "main",
  },
  {
    id: "members",
    label: "成员",
    href: "/members",
    title: "成员与组织",
    icon: UsersIcon,
    group: "main",
  },
  {
    id: "personal",
    label: "个人额度",
    href: "/personal",
    title: "个人额度",
    icon: WalletIcon,
    group: "main",
  },
  {
    id: "models",
    label: "模型价格",
    href: "/models",
    title: "模型价格",
    icon: TagIcon,
    group: "main",
  },
  {
    id: "docs",
    label: "接入文档",
    href: "/docs",
    title: "接入文档与错误码",
    icon: BookIcon,
    group: "footer",
  },
  {
    id: "logout",
    label: "退出登录",
    title: "退出登录",
    icon: LogOutIcon,
    group: "footer",
    onSelect: () => {},
  },
];

/** Fallback header title and document title suffix root. */
export const DEFAULT_PAGE_TITLE = "模型开放平台";

/** Document title template suffix (root layout metadata title.template). */
export const DOCUMENT_TITLE_SUFFIX = DEFAULT_PAGE_TITLE;

/**
 * Applies the `%s · 模型开放平台` document title template used by the root
 * layout metadata; an empty page title resolves to the bare platform title.
 */
export function documentTitleFor(pageTitle: string | null | undefined): string {
  if (!pageTitle) return DEFAULT_PAGE_TITLE;
  return `${pageTitle} · ${DOCUMENT_TITLE_SUFFIX}`;
}

export function routesInGroup(group: RouteGroup, routes = ROUTES): readonly RouteEntry[] {
  return routes.filter((route) => route.group === group);
}

export function getRouteById(id: string, routes = ROUTES): RouteEntry | undefined {
  return routes.find((route) => route.id === id);
}

export function getRouteByHref(href: string, routes = ROUTES): LinkRoute | undefined {
  return routes.find((route): route is LinkRoute => route.href === href);
}

/** Returns the header title for a pathname; unknown paths fall back to the default. */
export function getPageTitle(pathname: string, routes = ROUTES): string {
  const match = routes.find(
    (route): route is LinkRoute =>
      route.href !== undefined && isNavItemActive(route.href, pathname),
  );
  return match?.title ?? DEFAULT_PAGE_TITLE;
}

/** Whether a route href matches the current pathname (action items never match). */
export function isNavItemActive(href: string | undefined, pathname: string): boolean {
  if (href === undefined) {
    return false;
  }
  if (href === "/") {
    return pathname === "/";
  }
  return pathname === href || pathname.startsWith(`${href}/`);
}
