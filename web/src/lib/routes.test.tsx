import { describe, expect, it } from "vitest";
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
} from "@/components/icons";
import {
  DEFAULT_PAGE_TITLE,
  ROUTES,
  documentTitleFor,
  getPageTitle,
  getRouteById,
  getRouteByHref,
  isNavItemActive,
  routesInGroup,
  type ActionRoute,
} from "./routes";

describe("Route Config entries (console-ia §2)", () => {
  it("declares the seven main routes in order with labels, titles, hrefs and icons", () => {
    const main = routesInGroup("main");
    expect(
      main.map(({ id, label, href, title, group }) => ({ id, label, href, title, group })),
    ).toEqual([
      { id: "overview", label: "概览", href: "/", title: "概览", group: "main" },
      { id: "keys", label: "API Key", href: "/keys", title: "API Key 管理", group: "main" },
      { id: "usage", label: "用量", href: "/usage", title: "用量查询", group: "main" },
      { id: "logs", label: "调用记录", href: "/logs", title: "调用记录", group: "main" },
      { id: "projects", label: "项目", href: "/projects", title: "项目", group: "main" },
      { id: "members", label: "成员", href: "/members", title: "成员与组织", group: "main" },
      { id: "personal", label: "个人额度", href: "/personal", title: "个人额度", group: "main" },
      { id: "models", label: "模型价格", href: "/models", title: "模型价格", group: "main" },
    ]);
    expect(main.map((route) => route.icon)).toEqual([
      HomeIcon,
      KeyIcon,
      ChartIcon,
      ListIcon,
      FolderIcon,
      UsersIcon,
      WalletIcon,
      TagIcon,
    ]);
  });

  it("declares the footer group: docs link followed by the logout action", () => {
    const footer = routesInGroup("footer");
    expect(footer.map(({ id, label, title, group }) => ({ id, label, title, group }))).toEqual([
      { id: "docs", label: "接入文档", title: "接入文档与错误码", group: "footer" },
      { id: "logout", label: "退出登录", title: "退出登录", group: "footer" },
    ]);
    expect(footer[0].icon).toBe(BookIcon);
    expect(footer[0].href).toBe("/docs");
    expect(footer[1].icon).toBe(LogOutIcon);
    expect(footer[1].href).toBeUndefined();
    expect(typeof (footer[1] as ActionRoute).onSelect).toBe("function");
  });

  it("has exactly ten entries", () => {
    expect(ROUTES).toHaveLength(10);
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

  it("gives every link route a path-style href and supports footer action items without an href", () => {
    for (const route of ROUTES.filter((entry) => entry.href !== undefined)) {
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
    expect(getRouteById("keys")?.title).toBe("API Key 管理");
    expect(getRouteById("models")?.href).toBe("/models");
    expect(getRouteById("models")?.label).toBe("模型价格");
    expect(getRouteById("missing")).toBeUndefined();
    expect(getRouteByHref("/")?.title).toBe("概览");
    expect(getRouteByHref("/logs")?.label).toBe("调用记录");
    expect(getRouteByHref("/missing")).toBeUndefined();
    expect(getRouteByHref("/docs")?.title).toBe("接入文档与错误码");
  });
});

describe("getPageTitle", () => {
  it("maps every route href to its page title", () => {
    expect(getPageTitle("/")).toBe("概览");
    expect(getPageTitle("/keys")).toBe("API Key 管理");
    expect(getPageTitle("/usage")).toBe("用量查询");
    expect(getPageTitle("/logs")).toBe("调用记录");
    expect(getPageTitle("/projects")).toBe("项目");
    expect(getPageTitle("/members")).toBe("成员与组织");
    expect(getPageTitle("/personal")).toBe("个人额度");
    expect(getPageTitle("/models")).toBe("模型价格");
    expect(getPageTitle("/docs")).toBe("接入文档与错误码");
  });

  it("matches nested paths under a route", () => {
    expect(getPageTitle("/logs/some-request")).toBe("调用记录");
  });

  it("falls back to the default title for an unknown pathname", () => {
    expect(getPageTitle("/unknown")).toBe(DEFAULT_PAGE_TITLE);
    expect(DEFAULT_PAGE_TITLE).toBe("模型开放平台");
  });
});

describe("documentTitleFor", () => {
  it("applies the %s · 模型开放平台 document title template", () => {
    expect(documentTitleFor("概览")).toBe("概览 · 模型开放平台");
    expect(documentTitleFor("API Key 管理")).toBe("API Key 管理 · 模型开放平台");
  });

  it("returns the bare platform title when the page title is empty", () => {
    expect(documentTitleFor("")).toBe("模型开放平台");
    expect(documentTitleFor(undefined)).toBe("模型开放平台");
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
    expect(isNavItemActive("/logs", "/logs/detail")).toBe(true);
  });

  it("never marks an action item (no href) active", () => {
    expect(isNavItemActive(undefined, "/")).toBe(false);
    expect(isNavItemActive(undefined, "/logout")).toBe(false);
  });
});
