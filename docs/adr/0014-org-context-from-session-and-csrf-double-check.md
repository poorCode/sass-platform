# `org_id` 从会话派生而非请求参数；写操作要求 `X-CSRF-Token` + Origin 双校验

控制面 API 的租户上下文 `org_id` 只从服务端会话记录（`current_org_id`）派生，URL 与请求参数里不出现 `org_id`；切换组织走 `POST /console/session/org`（校验 active Membership 并写审计）。所有写操作（POST/PATCH/PUT/DELETE）要求与会话绑定的 `X-CSRF-Token` 自定义头，并校验 `Origin`/`Referer` 与配置站点 origin 一致，不通过 403 `csrf_failed`；控制台 API 只接受 `application/json`，默认不开放跨域。

## Considered Options

- **URL 路径带 `/orgs/:orgId/...` 每请求再校验 Membership**：REST 风格更明显，但把越权面扩大到每个端点，漏校验一次就是越权。未采用。
- **只靠 `SameSite=Lax`，不做 CSRF token**：Lax 能挡大部分跨站 POST，但同站子域/旧浏览器/边缘场景不完全可靠。未采用。
- **只加自定义头 `X-Requested-With`**：能挡简单跨站请求，但缺少与请求参数/会话绑定的校验。未采用。

## Consequences

- 所有控制面端点不需要 `org_id` 参数；仓储层用会话里的租户上下文构造函数（与 ADR-0001 的 tenant-scoped 仓储一致）。
- 切换组织的响应需要刷新前端所有数据；跨 Tab 的当前组织可能不一致（以服务端会话为准）。
- 前端每个写请求必须带 `X-CSRF-Token`；登录/接受邀请等未登录端点除外。