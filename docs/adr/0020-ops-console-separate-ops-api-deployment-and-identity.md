# `/ops` 内部运维页作为独立部署单元 `ops-api` 与独立身份体系，跨 Org 访问是受限例外

v1 的内部运维页 `/ops` 由新增的第 4 个部署单元 `ops-api` 提供内部 API（`/ops/api`，仅内网可达，独立进程与配置），页面在 `web/` 的 `(ops)` 路由组；账号、会话、cookie 与租户控制台完全隔离（`ops_users` / `ops_sessions`、单一 `ops_admin` 角色、`__Host-ops_session`、空闲 30 分钟/绝对 8 小时），账号由直连 PG 的 `opsctl` CLI 引导与管理；`ops-api` 有意跨 Organization 操作，不套 tenant-scoped 仓储（ADR-0001 的受限例外），改为端点显式限定作用域 + 全部写操作同事务写 `ops_audit_events`，影响租户的内部操作双写租户 `audit_events`（`actor=ops_admin:<opu_id>`）。

## Considered Options

- **`/ops/api` 放进 `console-api` 进程内的独立 route group**：少一个部署单元，但公网控制面进程同时承载内部运维 API，隔离只靠入口规则，一次路由/鉴权配置错误就会暴露运维面。未采用。
- **`/ops` 完全独立（`ops-api` 自带服务端渲染页面）**：隔离最彻底，但另起一套前端栈与样式/测试底座，与 `web/` 的 Next/HeroUI 复用相悖。未采用。
- **Organization 开通/User 停用/密码重置全部走 `opsctl` CLI 而非 `/ops`**：少几个页面，但把平台内部操作散到 SQL/CLI，易漏审计与校验；运维页最简表单与之共用认证与审计边界。未采用。
- **`opsctl` 通过 HTTP 调用 `ops-api` 管理账号**：首个账号无从引导，需要额外引导端点/后门。未采用。

## Consequences

- 部署单元由三个变为四个：`gateway`、`console-api`、`usage`、`ops-api`；#18 需为 `ops-api` 定内网入口、`OPS_API_URL`、副本与资源，并在 LB/Ingress 对公网拦截 `/ops` 与 `/ops/api`。
- 运维审计（`ops_audit_events`，24 个月，append-only，无查询 UI）与租户审计（`audit_events`）分开存储；跨越边界的影响租户操作两处都留痕，`audit_events.actor` 新增取值 `ops_admin:<opu_id>`。
- 运维写目录/价格/配额后统一 `INCR catalog:version`，网关 1 秒内刷新快照（沿用 ADR-0012）。
- `opsctl` 直连 PG，必须只在运维网络执行；它不提供迁移/播种/租户数据操作。
- 控制台新增未登录端点 `POST /console/api/auth/reset-password` 与 `(auth)` 路由 `/reset/[token]`（一次性令牌 1 小时，只存哈希，ops 不接触明文密码）；需同步更新 #8 身份文档与 #9 控制面 API 契约。
- 地图 Out of scope 的「内部运维后台（ops backoffice）」收窄为超出 `docs/architecture/ops-console.md` 范围的部分；审计查询 UI、批量导入导出、细粒度权限、SSO/TOTP v1 不做。
