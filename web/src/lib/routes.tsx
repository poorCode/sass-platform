import type { ComponentType } from "react";
import { HomeIcon, type IconProps } from "@/components/icons";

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

/** Default config: main group only, no footer actions (nothing is a dead link). */
export const ROUTES: readonly RouteEntry[] = [
  {
    id: "overview",
    label: "概览",
    href: "/",
    title: "概览",
    icon: HomeIcon,
    group: "main",
  },
];

/** Fallback header title and document title suffix root. */
export const DEFAULT_PAGE_TITLE = "模型开放平台";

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
  const match =
    getRouteByHref(pathname, routes) ??
    routes.find(
      (route): route is LinkRoute =>
        route.href !== undefined &&
        route.href !== "/" &&
        pathname.startsWith(`${route.href}/`),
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
