# 控制台前端用 Next.js 同源 BFF 反代 `/console/api`，Server Component 取数、Client Component 做交互

控制台 `web/` 的浏览器只访问 Next.js 同源：`next.config.ts` 的 `rewrites` 把 `/console/api/:path*` 反代到 `console-api`（`CONSOLE_API_URL`），cookie 同源透传。页面默认用 Server Component 服务端取数（转发 cookie、生成 `x-request-id`，401 时 `redirect('/login')`），交互动作由 Client Component 调同源 `/console/api/*` 并带 `X-CSRF-Token`。不引入客户端数据缓存库（TanStack Query/SWR 等）；列表筛选、分页、时间范围、详情深链由 URL query 驱动，写操作成功后 `router.refresh()`。

## Considered Options

- **纯客户端 SPA（全部 `"use client"` + fetch）**：更接近模板旧页面写法，但首屏慢、401/鉴权逻辑在客户端分散，跨域 cookie/CSRF 配置更复杂。未采用。
- **Server Component + Server Action**：写操作可以走 action，但和 #9 的 REST 契约不一致，鉴权/CSRF/错误 envelope 需要二次适配。未采用。
- **客户端数据缓存库（TanStack Query）**：缓存/重试能力现成，但当前数据量与交互复杂度不需要，多一套状态源与 URL query 易冲突。未采用。

## Consequences

- 浏览器不直连 `console-api`：`/console/api` 的 host-only cookie 与 CSRF 校验天然同源；`console-api` 不暴露给公网更好。
- 页面首屏与 401 跳转在服务端完成；`(app)` 布局先调 `GET /session`。
- 筛选/分页状态在 URL 里（可分享、可回退）；每次变更触发 Server Component 重新取数。
- 前端与 `console-api` 同版本发布（ADR-0015），无 URL 版本兼容负担。
- 单测覆盖纯逻辑（格式化、查询串、错误解析），E2E 覆盖真实流程。
