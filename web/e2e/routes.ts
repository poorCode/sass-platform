export const APP_TITLE = "模型开放平台";

/**
 * Authenticated `(app)` routes mirrored from the Route Config
 * (`src/lib/routes.tsx`, console-ia §2). Each entry is checked for heading,
 * document title and sidebar active state (T-WEB-03).
 */
export const ROUTES = [
  {
    path: "/",
    heading: "概览",
    navLabel: "概览",
    documentTitle: `概览 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/keys",
    heading: "API Key 管理",
    navLabel: "API Key",
    documentTitle: `API Key 管理 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/usage",
    heading: "用量查询",
    navLabel: "用量",
    documentTitle: `用量查询 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/logs",
    heading: "调用记录",
    navLabel: "调用记录",
    documentTitle: `调用记录 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/projects",
    heading: "项目",
    navLabel: "项目",
    documentTitle: `项目 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/members",
    heading: "成员与组织",
    navLabel: "成员",
    documentTitle: `成员与组织 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/personal",
    heading: "个人额度",
    navLabel: "个人额度",
    documentTitle: `个人额度 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/models",
    heading: "模型价格",
    navLabel: "模型价格",
    documentTitle: `模型价格 · ${APP_TITLE}`,
    navGroup: "main",
  },
  {
    path: "/docs",
    heading: "接入文档与错误码",
    navLabel: "接入文档",
    documentTitle: `接入文档与错误码 · ${APP_TITLE}`,
    navGroup: "footer",
  },
] as const;
