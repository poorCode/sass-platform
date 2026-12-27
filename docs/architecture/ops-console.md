# 最小内部运维页 `/ops`：账号、内部 API 与页面规格

#19「最小内部运维页 /ops：账号、内部 API 与页面规格」的产出。上游依赖：#2 领域模型与生命周期、#4 配额与限流、#6 模型目录与定价、#8 控制台身份（邀请/会话/审计）、#9 控制面 API 与 RBAC、#12 可观测性（错误 envelope、`x-request-id`）；测试编号与门禁见 `docs/operations/testing-strategy.md`（#17）。

本文件定稿 v1 的运维后台：**新增第 4 个部署单元 `ops-api`**，与租户控制台完全隔离；页面在 `web/` 的 `(ops)` 路由组 `/ops/*`。地图 Out of scope 的「内部运维后台（ops backoffice）」收窄为「超出本文件范围的部分」；本文件内的最小页面属 0→1 范围。

## 1. 范围

### 1.1 v1 包含

| 功能 | 来源 | 端点 |
|---|---|---|
| 模型目录：列表（全状态）、新建、编辑（`model_name` 不可改）、状态切换 | #6 §3、§5 | `/ops/api/models*` |
| 价格版本：查看、新增（不可改/删） | #6 §2 | `/ops/api/models/:id/prices` |
| Project 配额：查看、修改 | #4 §7 | `/ops/api/projects/:id/quota` |
| Organization 开通（生成首任 Owner 邀请链接）与挂起/恢复 | #8 §2、#2 生命周期 | `/ops/api/orgs*` |
| User 停用/启用、忘记密码的内部重置（生成一次性重置链接） | #8 §6、§7 | `/ops/api/users/:id/*` |

### 1.2 v1 不做

- 审计查询 UI 与 API：运维审计用 SQL 查询（`ops_audit_events`、租户 `audit_events`）。
- 批量导入导出、细粒度角色/权限（单一 `ops_admin`）、SSO/TOTP、`/ops` 内的账号管理页（由 `opsctl` CLI 管理）。
- 配额模板/套餐、Key/Project 的用户级管理（租户控制台负责）、支付/计费、数据修复工具。
- 其他超出本文件范围的内部后台能力（地图 Out of scope）。

## 2. 部署单元与边界

- **`ops-api`**：独立 Go 二进制/镜像与 `etc/ops-api.yaml`，与 `gateway`/`console-api`/`usage` 同 PG/Redis；进程隔离于公网 `console-api`。**仅在内部网络可达**：无任何公网入口；`web` 经内网 Higress Gateway `ops.<domain>`（不分配公网 IP）访问，`/ops/api` 由 `web` 反代到集群内 `ops-api` Service；`ops-api` 自身只暴露集群内 `*-metrics:6060`（`DevServer` pprof 关闭）与 `/healthz`、`/readyz`。Host/入口/`OPS_API_URL`/副本与资源见 `docs/operations/deployment.md` §2、§5 与 ADR-0021。
- **`web/` 的 `(ops)` 路由组**：同一 Next 应用新增 `/ops/*` 路由，极简 layout（无租户 `AppShell`、无侧栏 User Block），`next.config.ts` rewrite `/ops/api/:path*` → `OPS_API_URL`（同源反代，cookie 同源）；界面仅中文，浅色 / 暗色主题沿用 #11 约定（顶栏「切换主题」）。`OPS_API_URL` 各环境取值见 `docs/operations/deployment.md` §3。
- 部署单元总数由三个变为四个：`gateway`、`console-api`、`usage`、`ops-api`。

## 3. 账号、登录与会话

### 3.1 `ops_users` 与 `ops_sessions`

| 表 | 列 |
|---|---|
| `ops_users` | `ops_user_id`（`opu_` + ULID）、`email`（唯一、小写归一化）、`password_hash`（Argon2id，per-user salt）、`status`（`active`/`disabled`）、`created_at`、`updated_at`、`last_login_at` |
| `ops_sessions` | `session_id`、`token_hash`（SHA-256）、`ops_user_id`、`created_at`、`last_seen_at`、`idle_expires_at`、`absolute_expires_at`、`revoked_at`、`ip`、`user_agent` |

- 与租户 `users` / `sessions` **完全隔离**：独立表、独立 cookie、独立 Redis 前缀；租户 cookie 在 `/ops/api` 不被识别，反之亦然。
- 单一角色 `ops_admin`（#6）：`ops_users` 不设角色列，所有 active 账号等价。
- 密码策略同控制台（#8）：≥12 位、拒绝常见弱密码表与包含邮箱本地部分的密码、Argon2id。

### 3.2 `opsctl`（账号引导与管理）

- 独立运维 CLI（`opsctl`），**直连 PG**，复用后端共享包的 Argon2id 与校验逻辑（不重复实现）；在运维网络执行。
- 子命令：`opsctl ops-admin create`（email，密码交互输入，不走命令参数/历史）、`list`、`disable`、`enable`、`reset-password`（设新密码并撤销全部 ops 会话）。
- `/ops` 不做账号管理页，`ops-api` 不暴露 ops 账号管理 HTTP 端点。
- `opsctl` 不做迁移/播种（迁移执行方式由 #18 定）；不做租户数据操作。

### 3.3 登录与会话机制

- 登录 `POST /ops/api/auth/login`（JSON：`email` + `password`）→ 成功设 cookie 并返回 `{user, csrf_token}`；失败统一 401 `invalid_credentials`（不区分邮箱不存在/密码错），同一「邮箱 + IP」15 分钟 10 次失败 → 429 `too_many_attempts` + `Retry-After`（Redis 计数，成功清零）。
- 会话：256-bit 随机不透明令牌，服务端只存 `SHA-256(token)`；cookie `__Host-ops_session`（`HttpOnly; Secure; SameSite=Lax; Path=/`），与租户 `__Host-` 会话 cookie 名不同（co-exist 不冲突）。
- 热路径读 Redis（`ops_session:<sha256>`，TTL = 剩余有效期），写时同步 PG；Redis 不可用回源 PG；登出、账号停用、`opsctl reset-password`、`POST /auth/logout` 即时撤销。
- 超时比租户控制台更严：**空闲 30 分钟、绝对 8 小时**（可配置）；活动滑动续期。
- 写操作（POST/PATCH/PUT/DELETE，登录端点除外）要求 `X-CSRF-Token`（与会话绑定，登录下发）+ `Origin`/`Referer` 与配置站点 origin 一致，失败 403 `csrf_failed`；仅接受 `application/json`；不开放 CORS；响应头 `X-Content-Type-Options: nosniff`、`Referrer-Policy: same-origin`、`frame-ancestors 'none'`。
- SSO/TOTP v1 不做（内部网络可达 + 会话短时是边界）。

## 4. 内部 API 契约（`/ops/api`）

### 4.1 基础约定

- 前缀 `/ops/api`，无 URL 版本号；只认 `__Host-ops_session` cookie（不认控制台 cookie，不提供 API Key/PAT）。
- 仅 `application/json`；每个响应（含错误）带 `x-request-id`（`req_` + ULID）。
- 错误 envelope 复用 #7/#9：`{"error":{"message","type","param","code","request_id"}}`。
- 列表一律游标分页（`limit` 默认 50 最大 100 + `cursor`，响应 `{"items":[...],"next_cursor":...}`）。
- **跨 Org 是本服务的预期能力**：`ops-api` 不套 tenant-scoped 仓储（ADR-0001 的受限例外，见 ADR-0020）；每个端点显式限定作用域、写操作全部审计。

### 4.2 端点清单

#### 认证 / 会话

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/auth/login` | email + password → Set-Cookie + `{user, csrf_token}` |
| POST | `/auth/logout` | 删除当前 ops 会话 |
| GET | `/session` | 当前 ops 用户 + CSRF 令牌（刷新页面用）；401 时前端跳 `/ops/login` |

#### 模型目录与价格

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/models` | 全状态模型列表（过滤 `status`、`q` 按 `model_name` 模糊；游标分页）；含当前生效价格摘要与 `pt_multiplier_micro` |
| POST | `/models` | 新建模型：`model_name`、`provider`、`router_model_id`、`modalities[]`、`context_window`、`max_output_tokens`（必填正整数）；可选 `pt_multiplier_micro`（非负整数微单位，默认 `1000000` = `1.000000`，`0` = 不扣预算模型；非整数/字符串/布尔/越界等类型错误 → 400 `validation_failed` param `pt_multiplier_micro`）；`status` 固定 `active` |
| GET | `/models/:id` | 详情（含全部价格版本与 `pt_multiplier_micro`） |
| PATCH | `/models/:id` | 编辑 `provider`、`router_model_id`、`modalities`、`context_window`、`max_output_tokens`、`pt_multiplier_micro`（可选非负整数；负数或非整数/字符串/布尔/越界 → 400 `validation_failed` param `pt_multiplier_micro`）；带 `version` 乐观锁；带 `model_name` → 400 `validation_failed`（`param: model_name`） |
| POST | `/models/:id/status` | `{status, version}`：按 #6 状态机校验；非法转移 409 `invalid_state_transition`；`→retired` 距 `deprecated_at` < `retire_notice_days`（默认 30）→ 409 `retire_too_early`（无 bypass，紧急下架用 `disabled`） |
| GET | `/models/:id/prices` | 价格版本列表（按 `effective_from` 升序） |
| POST | `/models/:id/prices` | 新增价格版本：`effective_from`、`input_price`、`output_price`、`cache_read_price?`、`cache_write_price?`、`reasoning_price?`（每 1M token 整数微单位、非负）；`effective_from` 与已有版本重复 → 409 `conflict` |

#### Organization / Project / 配额

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/orgs` | Org 列表（`status` 过滤、`q` 按名称/ID；游标分页） |
| POST | `/orgs` | 开通 Org：`{name, owner_email}` → 单事务创建 `organizations` 行 + 一条 `invitations`（`role=owner`、`invited_by=system`、7 天过期、一次性令牌），响应含邀请链接与一次性令牌（仅此一次）供 ops 复制转发；接受走控制台 `/invite/[token]` |
| GET | `/orgs/:id` | Org 详情（name、status、created_at、成员/项目计数） |
| POST | `/orgs/:id/suspend` | `active → suspended`（禁止控制台登录与全部 API 调用，可恢复）；写审计并双写租户审计 |
| POST | `/orgs/:id/resume` | `suspended → active` |
| GET | `/orgs/:id/projects` | 该 Org 的 Project 列表（含 status） |
| GET | `/projects/:id/quota` | 当前生效配额（RPM/TPM/并发/月度 token 额度）+ 近 30 天峰值用量 |
| PATCH | `/projects/:id/quota` | 修改配额四个维度（正整数、非负；带 `project_version` 乐观锁）→ 更新 DB 后删除/失效配额缓存并 `INCR catalog:version`；即时生效，降配额不中断进行中请求 |

#### User（租户用户）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/users` | 按 email 精确搜索（必填 `email`）；返回 user_id、email、status、last_login_at、所属 Org 摘要 |
| POST | `/users/:id/disable` | 置 `disabled`，撤销全部租户会话（跨所有 Org）；Membership 保留展示，登录拒绝 |
| POST | `/users/:id/enable` | 恢复 `active` |
| POST | `/users/:id/reset-password` | 生成一次性重置链接（`password_reset_tokens`，见 §4.4），返回链接与令牌一次；同时撤销该用户全部会话并使其未用重置令牌失效（除新生成的）；写审计 |

> 审计查询 API v1 不提供；运维审计与租户审计用 SQL 查询（`ops_audit_events` / `audit_events`）。

### 4.3 错误码补充

在 #9 错误码表基础上，`/ops/api` 新增：

| HTTP | `type` | `code` | 含义 |
|---|---|---|---|
| 409 | `invalid_request_error` | `invalid_state_transition` | 模型状态机不允许该转移 |
| 409 | `invalid_request_error` | `retire_too_early` | `retired` 需距 `deprecated_at` ≥ `retire_notice_days` |
| 409 | `invalid_request_error` | `conflict` | 乐观锁版本陈旧 / `model_name` 重复 / 价格 `effective_from` 重复 |

复用 `validation_failed`、`invalid_request`、`unauthenticated`、`invalid_credentials`、`csrf_failed`、`not_found`、`too_many_attempts`、`internal_error`。

### 4.4 密码重置流程（`password_reset_tokens`）

- 新表 `password_reset_tokens`：`token_id`（`prt_` + ULID）、`user_id`、`token_hash`（SHA-256，只存哈希）、`created_by`（`opu_…`）、`expires_at`（1 小时）、`used_at`、`created_at`。
- `POST /ops/api/users/:id/reset-password` 生成令牌并返回一次性重置链接（如 `https://<console-domain>/reset/<token>`）与明文令牌一次；ops 复制后线下转交用户；再次生成使旧的未用令牌失效。
- 控制台新增：`(auth)` 路由 `/reset/[token]`（页面：令牌校验状态 + 新密码 + 确认密码）；`POST /console/api/auth/reset-password`（**未登录**、不需要 CSRF、按 IP 限流；body `{token, new_password}`）→ 校验令牌（有效、未过期、未使用）→ 设新密码、撤销该用户全部会话、标记令牌已用、写审计（`password_reset`）→ 前端跳 `/login`。无效/过期/已用统一 400 `invalid_request`（不泄露令牌状态）。
- ops 从不见到用户的新密码；审计只记「重置了谁」（`actor=ops_admin:<opu_id>`）。

### 4.5 写入规则（模型/价格/配额）

- **模型**：`model_name` 创建后不可变（PATCH 带它为 400 `validation_failed`, `param: model_name`）、创建时全局唯一（409 `conflict`）。`PATCH /models/:id` 与状态切换带 `version` 乐观锁，陈旧写入 409 `conflict`。**pt 倍率** `pt_multiplier_micro`：非负整数微单位（`1_000_000` = `1.000000` = 原价，`0` = 不扣预算模型）；新建省略时默认 `1.000000`，负数或非整数类型（如 `1.5`、`"1"`、`"abc"`、布尔、越界整数）→ 400 `validation_failed`（`param: pt_multiplier_micro`）；修改写入 `model.updated` 的 ops 审计 `before`/`after`（含 `pt_multiplier_micro`），提交后 `INCR catalog:version`，网关 1 秒内刷新目录快照中的倍率与当前生效价格。
- **状态机**（#6）：`active ↔ disabled`、`active → deprecated`、`deprecated → active|retired`、`retired` 终态。非法转移 409 `invalid_state_transition`。记录 `deprecated_at`；`→retired` 须 `now - deprecated_at ≥ retire_notice_days`（配置，默认 30 天），否则 409 `retire_too_early`；无 bypass。
- **价格版本**：只新增、不可改/删；`effective_from` 与已有版本重复 → 409 `conflict`；同一事务按 `effective_from` 重算相邻行：新行 `effective_to` = 下一版本 `effective_from` 或 `null`，前一行 `effective_to` = 新行 `effective_from`；`effective_from` 可在过去（回填）或未来；金额每 1M token 整数微单位、非负；`cache_write_price`/`reasoning_price` v1 可空。
- **配额**：`PATCH` 四维度取值校验（正整数、月度额度非负）；带 `project_version` 乐观锁；更新 DB 后删除/失效对应缓存并 `INCR catalog:version`；即时生效。
- **快照刷新**：任何目录/价格/默认配额写入提交后 `INCR catalog:version`（ADR-0012），网关 1s 内刷新、30s 兜底。

### 4.6 运维审计

- 新表 `ops_audit_events`（同一 PG，append-only）：`event_id`（`oae_` + ULID）、`actor`（`opu_…`）、`action`、`target_type`/`target_id`、`org_id`（可空）、`before`/`after` JSON（脱敏：不含密码、会话令牌、邀请令牌/重置令牌明文）、`ip`、`user_agent`、`created_at`；保留 **24 个月**，独立清理任务；v1 无查询 UI/API（SQL）。
- 每次 ops 写操作与业务变更**同事务**写入 `ops_audit_events`。
- **影响租户的内部操作**（Org 开通、挂起/恢复、配额修改、User 停用/启用、密码重置）同时向租户 `audit_events` 追加一条可见记录，`actor` 取值扩展为 `ops_admin:<opu_id>`（原 `user id | system` 之外新增取值）；模型/价格变更仅进 `ops_audit_events`。
- 字段级展示/脱敏与保留细节已由 #20 定稿（`docs/operations/audit-and-privacy.md`、ADR-0022）：`before`/`after` 按动作白名单、邮箱掩码、`user_agent` 截断 512 字节、`ip` 取 Higress `X-Forwarded-For` 最左有效项；`ops_audit_events` 月度分区 + 权限/触发器双保证 append-only；`opsctl` 与 `seed-catalog` 的 `actor=system` 写 `ops_audit_events`（`opsctl` 无 IP/UA）。

## 5. 页面规格（`web/` 的 `(ops)` 路由组）

- 路由（扁平、无租户 `AppShell`、极简 layout：顶栏品牌 + 当前 ops 用户 + 退出登录）：`/ops/login`（无 layout 或独立 `(ops-auth)` 最小卡片）、`/ops`（模型目录首页，重定向或直接渲染模型列表）、`/ops/models`、`/ops/models/new`、`/ops/models/[id]`、`/ops/orgs`、`/ops/orgs/[id]`、`/ops/users`。界面仅中文，浅色 / 暗色主题（顶栏「切换主题」）。
- 数据获取沿用 #11/ADR-0016 模式：Server Component 取数（转发 cookie、生成 `x-request-id`），`(ops)` 布局先调 `GET /ops/api/session`，401 → 重定向 `/ops/login`；Client Component 做交互并带 `X-CSRF-Token`；URL query 驱动筛选/分页；不引客户端缓存库。
- 列表交互（操作列图标按钮、搜索胶囊 / 筛选胶囊、清除筛选）沿用 `console-ia.md` §7「列表交互约定」。
- `/ops/login`：卡片（品牌 + 邮箱 + 密码 + 登录按钮）；统一凭据错误文案；429 显示 `Retry-After` 倒计时；已登录访问 → 跳 `/ops`。
- `/ops` / `/ops/models`：模型表格（`model_name`、`provider`、状态 Chip、上下文窗口、输出上限、当前生效价格摘要、更新时间）+ 状态筛选 + 搜索 + 「新建模型」按钮 + 游标分页。
- `/ops/models/new`：表单（`model_name`、`provider`、`router_model_id`、`modalities` 多选、`context_window`、`max_output_tokens`、可选 pt 倍率，默认 `1.000000`，输入小数换算为微单位整数，最多 6 位小数且非负）；提交成功跳详情；校验错误内联（`error.message` + 可复制 `request_id`）。
- `/ops/models/[id]`：基本信息编辑表单（`model_name` 只读展示，含 pt 倍率 6 位小数展示/编辑，`0` 显示为「不扣预算」并说明由公司承担、不计入个人预算）、状态切换按钮组（只显示合法转移；`→deprecated`、`→retired` 需确认，`retired` 提示 30 天公告约束与 `deprecated_at`）、价格版本表 + 「新增价格版本」弹窗（`effective_from`、各分项单价，说明半开区间与只增不改）；写成功 Toast + `router.refresh()`。
- `/ops/orgs`：Org 表格（名称、状态、成员/项目计数、创建时间）+ 「开通 Organization」弹窗（name + 首任 Owner email）→ 成功后显示**邀请链接 + 一次性令牌**（复制按钮，说明线下发送；仅此一次）；游标分页。
- `/ops/orgs/[id]`：Org 信息 + 挂起/恢复确认按钮（挂起说明影响：禁止登录与全部 API 调用）+ Project 列表（含状态、当前配额摘要、进配额编辑）+ 配额编辑表单（四维度）。
- `/ops/users`：按 email 精确搜索（必填）→ 用户信息卡（状态、last_login_at、所属 Org）+ 「停用」「启用」「生成密码重置链接」按钮（确认弹窗）→ 重置链接与令牌一次性展示 + 复制。
- 状态：骨架加载、空态、内联错误（`error.message` + 可复制 `request_id`）、写成功 Toast、提交中 Spinner+禁用；操作危险动作（挂起 Org、停用 User、`→retired`）用 AlertDialog 确认。

## 6. 测试与验收（`T-OPS-*`）

按 #17 的分层与门禁；在 `docs/operations/testing-strategy.md` §3 追加：

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-OPS-01 | 单元/集成 | ops 账号与租户身份完全隔离：租户 cookie 调 `/ops/api` 401；ops cookie 调 `/console/api` 401；`ops_sessions` 与 `sessions` 互不识别 |
| T-OPS-02 | 集成 | ops 登录失败 15 分钟 10 次 → 429 `too_many_attempts` + `Retry-After`；统一 401 `invalid_credentials`；会话空闲 30 分钟/绝对 8 小时；登出/停用/`opsctl reset-password` 即时撤销；CSRF 双校验 403 `csrf_failed` |
| T-OPS-03 | 集成 | 模型 `model_name` 不可变/全局唯一；`PATCH` 与状态切换乐观锁陈旧 409 `conflict`；状态机合法/非法转移全表；`→retired` 30 天约束 409 `retire_too_early` |
| T-OPS-04 | 集成 | 价格版本只增不改：`effective_from` 重复 409 `conflict`；相邻 `effective_to` 半开区间重算正确（含过去回填与未来版本）；整数微单位非负 |
| T-OPS-05 | 集成 | 写入提交后 `INCR catalog:version`，网关 1s 内刷新快照；配额修改删缓存并即时生效（降配额不中断进行中请求） |
| T-OPS-06 | 集成 | Organization 开通：单事务建 Org + 首任 Owner 邀请（7 天、一次性、`invited_by=system`），一次性令牌仅返回一次；接受走控制台 `/invite/[token]` 建号并成为 Owner |
| T-OPS-07 | 集成 | Org 挂起后控制台登录与全部 API 调用被拒并在恢复后恢复；User 停用撤销全部会话、Membership 保留、登录拒绝，启用后恢复 |
| T-OPS-08 | 集成 | 密码重置令牌：1 小时过期、一次性、再次生成使旧令牌失效；`POST /console/api/auth/reset-password` 设新密码、撤销全部会话、写审计；ops 不见明文密码；无效/过期/已用统一失败 |
| T-OPS-09 | 集成 | 运维审计：每次 ops 写操作与业务变更同事务写 `ops_audit_events`；影响租户的操作双写租户 `audit_events`（`actor=ops_admin:<opu_id>`）；`before`/`after` 不含密码/令牌明文；24 个月保留 |
| T-OPS-10 | E2E（Playwright，双 viewport，仅内网） | `/ops/login`、模型列表/新建/编辑/状态切换/价格新增/pt 倍率（默认 `1.000000`、`0` 显示「不扣预算」、编辑生效）、Org 开通（邀请链接一次性展示）、Org 挂起/恢复、配额编辑、User 搜索/停用/重置链接一次性展示；401 跳 `/ops/login`；CSRF 失败提示；仅中文；浅色 / 暗色主题 |
| T-OPS-11 | 单元 | `opsctl ops-admin create/list/disable/enable/reset-password` 直连 PG：Argon2id 哈希、唯一 email、disable 撤销会话；密码不从命令行参数读取 |

- CI 门禁：`ops-api` 的测试并入 `backend` job（新增测试路径同 `go test -race ./...`）；`web` job 的 E2E 增加 `(ops)` 路由 spec（仅内网/CI 环境）；部署层对公网拦截 `/ops` 与 `/ops/api` 的验证由 #18 的部署检查覆盖。

## 7. 与其他文档的同步

- `docs/data/model-catalog.md` §3：页面位置改为「`web/` 的 `(ops)` 路由组，由 `ops-api` 提供内部 API（本文件）」，悬挂点中「运维页面的 UI 与路由细节」关闭；§7 悬挂点「#11：…运维页面的 UI 与路由（`/ops`）细节」关闭。
- `docs/api/console-api.md`：§2.1 增加 `POST /auth/reset-password`（未登录、按 IP 限流、不需 CSRF）；§10 悬挂点「内部运维 `/ops` 的路径前缀与 API 契约」关闭；§2.8 的 `/ops` 说明指向本文件。
- `docs/architecture/console-identity.md` §6/§7：账号停用、忘记密码内部重置的入口指向 `/ops` 与 `opsctl`；`audit_events.actor` 取值扩展为 `user id | system | ops_admin:<opu_id>`。
- `docs/architecture/console-ia.md` §11：「运维 `/ops` 页面」改为已由本文件定稿；新增控制台 `(auth)` 路由 `/reset/[token]`（§2.1 路由清单同步）。
- `docs/operations/testing-strategy.md` §3 追加 §6 的 `T-OPS-*` 表；§3.9 审计隐私条目保持待 #20。
- `docs/operations/runbook.md` 中「`/ops` 置 `disabled`」的路径明确为 `web/` `/ops/models/[id]`。
- 部署文档（#18）：`docs/operations/deployment.md` 已定五个 workload（含 `web`）、`OPS_API_URL`、`ops-api` 仅集群内 Service 经内网 Higress Gateway `ops.<domain>` → `web` 反代（公网无此 listener）。

## 8. 悬挂点

- ~~`ops-api` 的具体 Host/域名/端口、内网入口（LB/Ingress 规则）、`OPS_API_URL` 各环境取值、`ops-api` 副本与资源——由 #18 定。~~ → 已由 `docs/operations/deployment.md` 定稿。
- ~~`ops_audit_events` 与租户 `audit_events` 的字段级脱敏/可见性、`last_login_at` 可见性、保留策略——由 #20 定。~~ → 已由 `docs/operations/audit-and-privacy.md` 定稿。
- 审计 SQL 查询模板（运维日常用）——实现阶段补或 #12 runbook 增补。
- 覆盖率关键包清单在实现切片（#21）中细化 `ops-api` 相关包名。
