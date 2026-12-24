import { describe, expect, it } from "vitest";
import { HomeIcon } from "@/components/icons";
import {
  DEFAULT_PAGE_TITLE,
  ROUTES,
  getPageTitle,
  getRouteById,
  getRouteByHref,
  isNavItemActive,
  routesInGroup,
  type ActionRoute,
} from "./routes";

describe("Route Config default entries", () => {
  it("declares Overview in the main group in order", () => {
    const main = routesInGroup("main");
    expect(
      main.map(({ id, label, href, title, group }) => ({ id, label, href, title, group })),
    ).toEqual([{ id: "overview", label: "概览", href: "/", title: "概览", group: "main" }]);
    expect(main.map((route) => route.icon)).toEqual([HomeIcon]);
  });

  it("has an empty footer group by default (no Log out or dead links)", () => {
    expect(routesInGroup("footer")).toEqual([]);
    expect(ROUTES.filter((route) => route.group === "footer")).toEqual([]);
    expect(ROUTES.some((route) => route.href === "/logout")).toBe(false);
  });
});

describe("Route Config integrity", () => {
  it("gives every entry a unique id, a unique href, and the required fields", () => {
    const ids = ROUTES.map((route) => route.id);
    expect(new Set(ids).size).toBe(ids.length);

    const hrefs = ROUTES.flatMap((route) => (route.href === undefined ? [] : [route.href]));
    expect(new Set(hrefs).size).toBe(hrefs.length);

    for (const route of ROUTES) {
      expect(route.id).not.toBe("");
      expect(route.label).not.toBe("");
      expect(route.title).not.toBe("");
      expect(typeof route.icon).toBe("function");
    }
  });

  it("gives every main-group entry a path-style href and supports footer action items without an href", () => {
    for (const route of ROUTES.filter((entry) => entry.group === "main")) {
      expect(route.href?.startsWith("/")).toBe(true);
    }

    const action: ActionRoute = {
      id: "action",
      label: "Action",
      title: "Action",
      icon: HomeIcon,
      group: "footer",
      onSelect: () => {},
    };
    expect(action.href).toBeUndefined();
    expect(typeof action.onSelect).toBe("function");
    expect(isNavItemActive(action.href, "/logout")).toBe(false);
  });
});

describe("route lookup", () => {
  it("looks up entries by id and by href", () => {
    expect(getRouteById("overview")?.label).toBe("概览");
    expect(getRouteById("missing")).toBeUndefined();
    expect(getRouteByHref("/")?.title).toBe("概览");
    expect(getRouteByHref("/missing")).toBeUndefined();
  });
});

describe("getPageTitle", () => {
  it("maps / to Overview", () => {
    expect(getPageTitle("/")).toBe("概览");
  });

  it("falls back to the default title for an unknown pathname", () => {
    expect(getPageTitle("/unknown")).toBe(DEFAULT_PAGE_TITLE);
    expect(DEFAULT_PAGE_TITLE).toBe("模型开放平台");
  });
});

describe("isNavItemActive", () => {
  it("marks the root route active only on /", () => {
    expect(isNavItemActive("/", "/")).toBe(true);
    expect(isNavItemActive("/", "/keys")).toBe(false);
    expect(isNavItemActive("/", "/unknown")).toBe(false);
  });

  it("marks a nested route active for its own path and descendants", () => {
    expect(isNavItemActive("/keys", "/keys")).toBe(true);
    expect(isNavItemActive("/keys", "/keys/details")).toBe(true);
    expect(isNavItemActive("/keys", "/keys/details/1")).toBe(true);
    expect(isNavItemActive("/keys", "/keys-archive")).toBe(false);
    expect(isNavItemActive("/keys", "/")).toBe(false);
  });

  it("never marks an action item (no href) active", () => {
    expect(isNavItemActive(undefined, "/")).toBe(false);
    expect(isNavItemActive(undefined, "/logout")).toBe(false);
  });
});
