# 控制面 API 契约（`/console/api`）草案

#9「控制面 API 契约与 RBAC 权限矩阵」的产出。上游依赖：#2 领域模型与隔离、#3 API Key、#4 配额、#5 用量/调用记录、#6 模型目录、#7 错误 envelope 风格、#8 控制台身份/会话/邀请。

## 1. 基础约定

- **路径前缀 `/console/api`**，无 URL 版本号：控制台前端与 `console-api` 同版本发布，与对外 `/v1` 分离发布线。
- 仅接受 `application/json`（拒绝表单/文本），CORS 默认不开放跨域。
- 鉴权：**只认控制台会话 cookie**（#8：`__Host-` 前缀、`HttpOnly; Secure; SameSite=Lax`，服务端只存令牌哈希）。**不提供 API Key 或个人访问令牌**调用控制面 API（见 ADR-0015）。未登录 → 401 `unauthenticated`。
- 写操作（POST/PATCH/PUT/DELETE，登录/接受邀请等未登录端点除外）要求 `X-CSRF-Token` + `Origin`/`Referer` 校验（#8、ADR-0014），失败 403 `csrf_failed`。
- 每个响应（含错误）带 `x-request-id`（`req_` + ULID）。
- 错误 envelope 沿用 #7：`{"error":{"message","type","param","code","request_id"}}`。
- 所有作用于**会话当前 Org**，`org_id` 不出现在 URL（ADR-0014）；切换组织走 `POST /session/org`。

## 2. 端点清单

### 2.1 认证 / 会话

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/auth/login` | 邮箱+密码登录；成功建会话（Set-Cookie）并返回 `{user, orgs, current_org_id, csrf_token}` |
| POST | `/auth/logout` | 删除当前会话 |
| POST | `/auth/accept-invite` | 携带邀请令牌：无账号则设密码建号并登录；已有账号需已登录后接受 |
| POST | `/auth/change-password` | 二次确认（当前密码）；撤销该用户全部会话并重新登录当前会话 |
| GET | `/session` | 当前用户 + 当前 Org + 角色 + CSRF 令牌 + Org 列表（切换用） |
| POST | `/session/org` | 切换当前 Org（校验 active Membership；写审计） |
| POST | `/auth/forgot-password` | 预留，v1 不启用（#8：忘记密码走内部运维重置） |
| POST | `/auth/reset-password` | 未登录、不需 CSRF、按 IP 限流；`{token, new_password}` 校验一次性重置令牌（1 小时）→ 设新密码、撤销该用户全部会话、写审计；无效/过期/已用统一 400 `invalid_request`（#19，见 `docs/architecture/ops-console.md` §4.4） |
| POST | `/client-errors` | **不需要登录**（按 IP/会话限流）；控制台前端错误上报 `{route, message, stack?, request_id?, user_agent}`；写结构化日志 + 计数器指标，不落库、不存 PII；失败静默（#12 §6） |
| GET | `/auth/invitations/:token` | 未登录、不需 CSRF：邀请令牌预览（`{status, org_name, inviter, role, email, has_account, expires_at}`）；`/invite/[token]` 页面在展示接受表单前校验令牌（有效 `pending` / `expired` / `revoked` / `accepted` / `invalid`，不泄露未知令牌细节） |
| GET | `/auth/reset-password/:token` | 未登录、不需 CSRF：一次性重置令牌校验（`{valid}`）；有效、过期、已用、未知统一 `valid: false`（不区分，ops-console §4.4）；`/reset/[token]` 页面用 |

### 2.2 组织 / 成员 / 邀请

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/org` | 当前 Org 信息（id、name、status、created_at） |
| PATCH | `/org` | 改 Org 名称 |
| GET | `/members` | 成员列表（user、role、status、joined_at、last_login_at；Owner/Admin 另含 `personal_quota: {monthly_pt_micro, used_pt_micro, source}` 与 `pending_quota_request: {request_id, requested_pt_micro, created_at}`（仅当该成员有待审批提额申请时出现））；`q` 按邮箱模糊搜索（大小写不敏感）；Developer/Viewer 响应中省略 `last_login_at`、`personal_quota` 与 `pending_quota_request`（不返回 null） |
| PATCH | `/members/:id` | 改角色（非 Owner 目标；Owner 只能由 Owner 授予/撤销） |
| PATCH | `/members/:id/personal-quota` | 设置成员个人额度（Owner/Admin）：`:id` 为 `mem_id`；body `{monthly_pt_micro}` 整数 ≥ 0（微 pt，0 = 禁止调用；经 `.api` `validate:"gte=0"` + 共享 `validate.Parse` 校验：缺失/null/非数字/非整数（含小数、字符串、布尔、越界）/负数 → 400 `validation_failed` param `monthly_pt_micro`，格式非法 JSON → 400 `invalid_request`）；同事务写 `personal_quota.update` 审计（before/after 仅 `monthly_pt_micro` 与 `source`）；提交后删除个人额度配置缓存 `quota:personal:cfg:<org_id>:<user_id>` 即时生效（降额不中断进行中请求）；跨 Org / 不存在 / 已移除成员 → 404 `not_found`；返回更新后的成员摘要（含 `personal_quota`） |
| DELETE | `/members/:id` | 移除成员（最后一名 active Owner 拒绝） |
| POST | `/members/leave` | 当前用户退出当前 Org（最后一名 Owner 拒绝） |
| GET | `/invitations` | 邀请列表（email、role、status、expires_at、invited_by）；`q` 按邮箱模糊搜索（大小写不敏感） |
| POST | `/invitations` | 创建邀请（email、role）；响应含邀请链接与一次性令牌 |
| POST | `/invitations/:id/resend` | 重发（覆盖令牌；最多 3 次） |
| DELETE | `/invitations/:id` | 撤销邀请 |

### 2.3 项目

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/projects` | 项目列表（含 status、归档/创建时间）；`q` 按名称模糊搜索（大小写不敏感） |
| POST | `/projects` | 创建项目（name，同 Org 活动项目内唯一） |
| GET | `/projects/:id` | 项目详情 |
| PATCH | `/projects/:id` | 改名 |
| POST | `/projects/:id/archive` | 归档（只读；Key 鉴权立即失效） |
| POST | `/projects/:id/unarchive` | 恢复 active |
| DELETE | `/projects/:id` | 软删（同时软删其 Key 并使其立即失效） |

### 2.4 API Key（挂在项目下）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/projects/:id/keys` | Key 列表（元数据：id、name、last4、status、expires_at、last_used_at、created_by、created_at；**不含明文**） |
| POST | `/projects/:id/keys` | 创建 Key（name、可选 expires_at）；**响应返回明文一次**；单 Project 非吊销 Key 上限 20 |
| PATCH | `/keys/:id` | 重命名 |
| POST | `/keys/:id/disable` | 禁用（立即生效，#3） |
| POST | `/keys/:id/enable` | 启用 |
| POST | `/keys/:id/rotate` | 轮换：原子创建新 Key（返回明文）+ 吊销旧 Key |
| DELETE | `/keys/:id` | 吊销（终态） |
| GET | `/keys/:id/events` | 该 Key 的审计事件（游标分页） |

### 2.5 配额

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/projects/:id/quota` | 当前生效配额（RPM/TPM/并发/月度 token 额度）+ 近 30 天峰值用量。**v1 只读**：修改仅平台内部操作（#4） |

### 2.6 用量

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/usage` | 按维度（project / key / model）+ 时间范围聚合；`granularity=hour\|day`；读 #5 的小时/天桶 |
| GET | `/usage/summary` | 概览 KPI（请求数、token 合计、错误率、近 N 天曲线） |
| POST | `/usage/exports` | 异步 CSV 导出（UsageEvent 级明细，上限约 100 万行），返回导出任务 id |
| GET | `/usage/exports/:id` | 导出任务状态 + 下载链接 |
| GET | `/usage/exports/:id/download` | 下载已完成的 CSV 导出文件（需登录会话；跨 Org 404） |

### 2.7 调用记录

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/call-records` | 分页列表；过滤 `project`/`key`/`model`/`status`/`error_code`/`request_id`/`from`/`to`；默认最近 24h |
| GET | `/call-records/:request_id` | 详情（含 `UsageEvent` 定位链接、上游错误摘要、`usage_note`） |

### 2.8 模型目录与审计

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/models` | 可调用模型（`active` + `deprecated`）+ 当前生效价格（每 1M token 单价与计费单位）+ `pt_multiplier_micro`（pt 倍率，`0` = 不扣预算模型）与折后 pt 单价 `pt_input_price` / `pt_output_price` / `pt_cache_read_price`（当前价格 × 倍率，half-up 整数微单位；源分项为 null 或当前无价格版本时为 null；v1 只对输入/输出/缓存读计价，不暴露缓存写）；`q` 按模型名模糊搜索（大小写不敏感）；`sort=name|price`（默认 `name`；`price` 按当前输入价升序、同价按模型名、无价格版本排最后，游标含排序键）；`budget=all|non_budget|budget`（`non_budget` = 倍率为 0，`budget` = 倍率 > 0）；不暴露 `router_model_id` |
| GET | `/models/summary` | 模型价格页 KPI：`available_count`（可调用模型数）、`non_budget_count`（倍率为 0 的可调用模型数）、`max_input_price` / `min_input_price`（`{model_name, input_price}`，仅统计有当前生效价格的可调用模型，同价取模型名字典序最小；无则 `null`）；RBAC 读取 |
| GET | `/audit-events` | 审计事件查询（Owner/Admin）；过滤 `from`/`to`/`actor`/`action`/`target`；游标分页 |

### 2.9 个人 API Key（所有 active 角色，仅本人）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/personal/api-key` | 当前用户未吊销的 Personal API Key 元数据（`key_id`、`last4`、`masked`（`sk-••••••••<last4>`）、`status`、`created_at`、`last_used_at`、`project_id`、`project_name`；无则 `key: null`）+ `has_active_project`；**永不含明文或哈希**；只返回会话用户自己的 Key |
| POST | `/personal/api-key` | 创建本人 Personal API Key：绑定组织内按 `(created_at, id)` 最早的 active Project；返回 201 `{key, secret}`，**明文只返回一次**；已有未吊销 Key → 409 `conflict`；无 active Project → 409 `conflict`（提示先创建项目）；接受可选 `Idempotency-Key`；写审计 `personal_api_key.create` |
| POST | `/personal/api-key/rotate` | 原子创建新 Key（返回 200 `{key, secret}`，明文只返回一次）并吊销旧 Key，重新绑定当前最早的 active Project；无未吊销 Key 或无 active Project → 409 `conflict`（旧 Key 不变）；提交后立即删除旧 Key 的网关鉴权缓存；写审计 `personal_api_key.rotate`；接受可选 `Idempotency-Key` |

- 仅操作会话当前用户自身（`org_id`、`user_id` 均来自会话，URL 无成员 id），任何 active 角色（含 Viewer）可拥有自己的 Personal API Key；任何角色都看不到他人 Key 的明文或元数据。

- 状态机：`active` → `revoked`（终态，`revoked_at` 记录时间）；无 `disabled`、无到期（`expires_at`，如未来加入单列）；重置换新即 Key Rotation（旧 Key 立即失效，无宽限期）。Membership 被移除/退出或 User 被停用**不**修改 Key 状态，网关鉴权失败，重新加入/启用后恢复（见 `docs/architecture/data-plane-gateway.md` §2）。

### 2.10 个人额度（所有 active 角色，仅本人）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/personal/quota` | 本人当前 Quota Period（UTC 自然月）的个人额度视图：`monthly_pt_micro`（生效额度：`personal_quotas` 行值，无行则平台默认 200 pt = `200_000_000` 微 pt）、`used_pt_micro`（当月经 `usage_costs` pt 账本合计）、`remaining_pt_micro`（= 额度 − 已用，可超支为负）、`source`（`set` 管理员设置 / `default` 平台默认）、`default_monthly_pt_micro`、`period_start` / `period_end` / `reset_at`（UTC 月初与下月月初，RFC 3339，`reset_at` = `period_end`）、`exhausted`（`used_pt_micro >= monthly_pt_micro`，显式 0 额度为 `true`）、`month` 本月 KPI（`{requests, total_tokens, pt_micro, covered_models}`，来自 `usage_aggregates` 日桶的 `user_id` 维度与 `usage_costs`，`covered_models` 为当月有活动的模型数）；只返回会话用户自己的数据 |

- 显式 `monthly_pt_micro = 0` 的 `personal_quotas` 行表示禁止调用（`source: "set"`），只有缺失行才继承平台默认值。
- 个人额度配置：console-api 与 gateway 各有 `PersonalQuota.DefaultMonthlyPTMicro`（默认 `200000000` 微 pt，代码在配置省略时回退 200 pt）。

#### 提额申请（Quota Request，所有 active 角色，仅本人）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/personal/quota-requests` | 提交本人提额申请：body `{requested_pt_micro, reason}`（`.api` `validate:"gt=0"` / `validate:"required,max=500"` + 共享 `validate.Parse`：`requested_pt_micro` 为 > 0 的整数微 pt、`reason` 非空且 ≤ 500 字符，去除首尾空白后 1..500 字符由服务层复核；缺失/类型错误/越界/超长/纯空白 → 400 `validation_failed` param `requested_pt_micro` / `reason`）；已有 `pending` 申请 → 409 `conflict`（部分唯一索引 `(org_id, user_id) WHERE status = 'pending'` 兜底，唯一冲突同样映射 409）；创建 `qtr_` + ULID 记录，成功返回 201 `{request_id, requested_pt_micro, reason, status: "pending", decision_note: null, decided_at: null, created_at, updated_at}`；同事务写审计 `quota_request.create`（after 仅 `requested_pt_micro`、`status`、`reason`）；接受可选 `Idempotency-Key` |
| GET | `/personal/quota-requests` | 本人全部申请（所有状态），按 `created_at DESC` 游标分页（`limit` 默认 50 最大 100，`cursor`）；响应 `{items, next_cursor}`，item 同上 |
| POST | `/personal/quota-requests/:id/cancel` | 仅本人 `pending` 申请可取消：→ `cancelled`（`decided_by` = 本人、`decided_at` / `updated_at` = 当前时间），写审计 `quota_request.cancel`；非 `pending` → 409 `conflict`；他人或跨 Org 的 id、不存在 → 404 `not_found`；返回更新后的申请 |

#### 提额申请审批（Owner/Admin）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/quota-requests` | 本组织提额申请列表（Owner/Admin；其余角色 403 `forbidden`）：查询 `status=pending\|approved\|rejected\|cancelled\|all`（默认 `pending`；非法 → 400 `validation_failed` param `status`）；按 `created_at DESC` 游标分页（`limit` 默认 50 最大 100）；item 含申请人 `user_id`、`email`（Owner/Admin 可见完整邮箱，同 `/members`）、`requested_pt_micro`、`reason`、`status`、`decision_note`、`decided_by`、`decided_at`、`created_at`、`updated_at` |
| POST | `/quota-requests/:id/approve` | 批准（仅 Owner/Admin；仅 `pending`，否则 409 `conflict`；**不能审批自己的申请** → 403 `forbidden`；跨 Org / 不存在 → 404 `not_found`）：同一事务把该成员 `personal_quotas.monthly_pt_micro` 设为 `requested_pt_micro`（`updated_by` = 审批人）、申请置 `approved`（`decided_by` / `decided_at` / `updated_at`）、写审计 `quota_request.approve`（before 含该成员原生效额度 `monthly_pt_micro` / `source` 与申请 `requested_pt_micro` / `status` / `reason`，after 含新 `monthly_pt_micro` / `source: "set"` 与 `requested_pt_micro` / `status: "approved"` / `reason`）；提交后删除个人额度配置缓存 `quota:personal:cfg:<org_id>:<user_id>` 即时生效；返回更新后的申请（含申请人 `user_id` / `email`） |
| POST | `/quota-requests/:id/reject` | 拒绝（仅 Owner/Admin；仅 `pending` 否则 409 `conflict`；不能拒绝自己的申请 → 403 `forbidden`；跨 Org / 不存在 → 404 `not_found`）：body `{note?}`（可选字符串；`.api` `validate:"max=500"` + 共享 `validate.Parse`：非字符串或超过 500 字符 → 400 `validation_failed` param `note`，去除首尾空白后为空/省略/`null` 不写备注）；置 `rejected` + `decision_note` + `decided_by` / `decided_at`，写审计 `quota_request.reject`（after 含 `status`、`requested_pt_micro`、`reason` 与可选 `note`）；**不改额度**；返回更新后的申请 |

### 2.11 个人用量与花费（所有 active 角色，仅本人）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/personal/usage` | 本人当前 Org 的用量与花费：参数 `from`/`to`（RFC 3339 UTC，默认 `to` = 当前时刻、`from` = `to − 24h`；`from < to`，范围 **≤ 30 天**且 **`from` 不得早于当前时刻 − 30 天**（「最多可查过去 30 天」，服务端校验，page 构建边界与请求间的时钟差容差 1 分钟）；超出或非法 → 400 `validation_failed`：`from < to` 或早于过去 30 天边界 → `param=from`（消息 `time range must be within the last 30 days`），跨度超过 30 天 → `param=to`（消息 `time range must be at most 30 days`）；`from`/`to` 越界分别以 `param=from`/`to` 报告）、`granularity=hour\|day`（默认 `day`）、可选 `model`（内部 `model_id` 或公开 `model_name`）。响应：`granularity`、`from`、`to`、`model`（解析后的内部模型 ID，未过滤为空）、`totals`（`{requests, total_tokens, pt_micro, covered_models}`，仅本人）、`buckets`（按 `bucket_start` 升序的 UTC 小时/天桶：`bucket_start`、`requests`、`total_tokens`、`pt_micro` 与按模型的 `models: [{model_id, model_name, requests, total_tokens, pt_micro}]`，供「总量 / 按模型」切换；只返回有数据的桶，缺桶由前端补齐）、`by_model`（区间按模型细分：`model_id`、`model_name`、`requests`、`input_tokens`、`cache_read_tokens`、`total_tokens`、`cache_hit_rate`（`cache_read / (input + cache_read)`，分母为 0 时 `null`）、`pt_micro`、`share`（占区间 `pt_micro` 的 0..1 比例，区间总 pt 为 0 时为 0））。请求/Token 来自 `usage_aggregates`（`user_id` 维度），pt 来自 `usage_costs` 账本；单模型每日趋势 = 同一端点带 `model` 与 `granularity=day` |

- 仅操作会话当前用户自身（`org_id`、`user_id` 均来自会话，URL 无用户参数）；数据始终限定在当前 Org 与会话用户，其他成员与其他 Org 的行永不出现。
- `covered_models` 为区间内 `usage_aggregates` 有活动的去重模型数（与 `GET /personal/quota` 的 `month.covered_models` 同口径）；仅在 pt 账本出现（无聚合行）的模型仍出现在 `buckets[].models` / `by_model` 中。


> 内部运维页面（`/ops`，模型/价格/配额/Org 开通/User 运维，见 #6、#19）走独立部署单元 `ops-api` 的 `/ops/api` 与独立账号体系 `ops_users`，不在 `/console/api` 内（见 `docs/architecture/ops-console.md`、ADR-0020）。

## 3. RBAC 权限矩阵

| 操作 | Owner | Admin | Developer | Viewer |
|---|---|---|---|---|
| 读取 org / 成员 / 项目 / Key 元数据 / 配额 / 用量 / 调用记录 / 模型 / 接入文档 | ✓ | ✓ | ✓ | ✓ |
| API Key 全部写操作（创建、重命名、禁用、启用、轮换、吊销） | ✓ | ✓ | ✓ | — |
| 项目创建 / 改名 / 归档 / 恢复 / 删除 | ✓ | ✓ | — | — |
| 邀请创建 / 重发 / 撤销；成员移除；改非 Owner 角色 | ✓ | ✓ | — | — |
| 改 Org 名称 | ✓ | ✓ | — | — |
| 授予 / 撤销 Owner 角色（含 Owner 转移） | ✓ | — | — | — |
| 读取本人个人额度（`GET /personal/quota`，仅本人） | ✓ | ✓ | ✓ | ✓ |
| 读取本人个人用量与花费（`GET /personal/usage`，仅本人） | ✓ | ✓ | ✓ | ✓ |
| 设置成员个人额度（`PATCH /members/:id/personal-quota`）；`GET /members` 返回 `personal_quota` | ✓ | ✓ | — | — |
| 查看审计事件 | ✓ | ✓ | — | — |
| 提交 / 查看 / 取消本人提额申请（`POST/GET /personal/quota-requests`、`POST /personal/quota-requests/:id/cancel`，仅本人） | ✓ | ✓ | ✓ | ✓ |
| 查看 / 批准 / 拒绝提额申请（`GET /quota-requests`、`POST /quota-requests/:id/approve\|reject`） | ✓ | ✓ | — | — |
| 管理自己的 Personal API Key（查看 / 生成 / 重置，仅本人） | ✓ | ✓ | ✓ | ✓ |
| 改自己密码 / 退出 Org / 切换 Org | ✓ | ✓ | ✓ | ✓ |

- 无权限 → 403 `forbidden`。
- `memberships` 的角色变更**实时生效**：权限始终按最新 Membership 判定，不依赖会话里的旧角色快照。

## 4. 分页、过滤、排序

- 列表一律**游标分页**：`limit`（默认 50，最大 100）+ `cursor`（不透明 base64url）；响应 `{"items": [...], "next_cursor": "..." | null}`。
- 列表搜索用 `q`（`/members` 邮箱、`/invitations` 邮箱、`/projects` 名称、`/models` 模型名）：大小写不敏感的**子串**匹配（`ILIKE`，`%`/`_`/`\` 按字面匹配），与 `cursor` 组合使用（搜索条件变化时丢弃 `cursor`）。
- 默认按创建/事件时间倒序；`call-records` 可按事件时间或耗时排序（**白名单字段**，非法字段 400 `validation_failed`）。
- 时间参数 `from`/`to` 为 RFC 3339 UTC；`usage` 范围最长 **366 天**；`call-records` 默认最近 24 小时。
- 用量聚合返回时间桶数组（不是分页列表），桶按 `bucket_start` 升序。

## 5. 错误码

在 #7 envelope 基础上补控制面取值：

| HTTP | `type` | `code` | 含义 |
|---|---|---|---|
| 400 | `invalid_request_error` | `validation_failed` | 字段校验失败；`param` 指出字段 |
| 400 | `invalid_request_error` | `invalid_request` | 请求格式错误 |
| 401 | `authentication_error` | `unauthenticated` | 未登录或会话失效 |
| 401 | `authentication_error` | `invalid_credentials` | 登录邮箱或密码错误（不区分） |
| 403 | `permission_error` | `forbidden` | 角色权限不足 |
| 403 | `permission_error` | `csrf_failed` | CSRF 头或 Origin 校验失败 |
| 403 | `permission_error` | `organization_suspended` | 当前 Org 被挂起 |
| 404 | `not_found_error` | `not_found` | 资源不存在（含跨 Org 的 ID，不泄露存在性） |
| 409 | `invalid_request_error` | `conflict` | 唯一性/并发冲突（如项目重名） |
| 409 | `invalid_request_error` | `last_owner` | 不能降级/移除最后一名 active Owner |
| 409 | `invalid_request_error` | `project_archived` | 对已归档 Project 的写操作 |
| 409 | `invalid_request_error` | `invite_expired` | 邀请已过期/已被撤销 |
| 409 | `invalid_request_error` | `idempotency_conflict` | 同 `Idempotency-Key` 不同请求体 |
| 429 | `rate_limit_error` | `too_many_attempts` | 登录失败过多（+ `Retry-After`） |
| 500 | `server_error` | `internal_error` | 内部错误 |

- 成功：读 200；创建 201；写操作**返回更新后的资源对象**（DELETE 吊销/移除返回 200 + 结果摘要）。
- 301/302 不做；未登录前端路由处理由 #11 定。

## 6. 幂等键

- 创建类 POST（创建 Project、创建 API Key、创建邀请、轮换 Key、创建导出、创建 Personal API Key、重置 Personal API Key、提交提额申请 `POST /personal/quota-requests`）接受可选 `Idempotency-Key` 请求头（≤128 字符）。
- Redis 存 `(org_id, 端点, key)` → 请求体哈希 + 响应（含状态码），TTL **24 小时**；同 key 同 body 重放原响应；同 key 不同 body → 409 `idempotency_conflict`。
- **个人端点**（`POST /personal/api-key`、`POST /personal/api-key/rotate`、`POST /personal/quota-requests`）的幂等作用域为 `(org_id, user_id)`（按成员隔离）：同一 Org 内不同成员使用相同 `Idempotency-Key` 互不影响，绝不会重放他人的响应（包括一次性明文密钥或 `request_id`）；同一成员仍按上述规则重放/冲突。
- 不带 `Idempotency-Key` 则不去重（前端防重复提交自行处理）。
- **v1 不做批量端点**。

## 7. 租户隔离与状态语义

- 认证中间件（每个端点前）：会话校验 → 取 `current_org_id` → 校验 active Membership → 角色与租户上下文写入 ctx；数据访问一律用该上下文构造的 tenant-scoped 仓储（ADR-0001）。
- 资源 ID 按「当前 Org 作用域内」解析：**跨 Org 的 ID 一律 404 `not_found`**（不泄露存在性）。
- 角色权限不足 → 403 `forbidden`。
- Org `suspended` → 除登录/登出/`GET /session` 外，全部 403 `organization_suspended`。
- 归档 Project 的写操作（PATCH/归档/删 Key/改配额等）→ **409 `project_archived`**（控制面语义；数据面仍按 #7 返回 403 `project_archived`）。
- 成员被移除/角色被降级：会话仍有效，但权限按最新 Membership 实时判定；若 current_org 的 Membership 被移除 → 强制切换或会话失效（#8）。
- 会话失效/被撤销 → 401 `unauthenticated`。

## 8. 控制台会话对接

- 登录成功：`Set-Cookie`（会话令牌）+ 响应体返回 `{user, orgs, current_org_id, csrf_token}`。
- 前端随后每个请求：cookie 自动带 + 写请求带 `X-CSRF-Token`。
- `GET /session` 用于刷新页面时取当前用户/Org/角色/CSRF 令牌；401 时前端跳转登录页。
- 切换 Org：`POST /session/org` 更新会话 `current_org_id`，返回新的 `{current_org_id, role}`；前端刷新全部数据。
- 登出：删会话 + 清 cookie。

## 9. 审计事件

- `GET /audit-events`（Owner/Admin）支持 `from`/`to`/`actor`/`action`/`target` 过滤 + 游标分页；`GET /keys/:id/events` 返回该 Key 的审计子集。Developer/Viewer 调用返回 403 `forbidden`。
- 覆盖 #8 列出的全部写操作与登录事件：登录成功/失败（不记密码）、登出、邀请创建/重发/接受/撤销、角色变更/成员移除/退出、账号停用、改密码、切换组织、Project 创建/归档/恢复/删除、Key 创建/重命名/禁用/启用/轮换/吊销、Personal API Key 创建/轮换（`personal_api_key.create` / `personal_api_key.rotate`，目标 `personal_api_key`）、个人额度设置（`personal_quota.update`，目标 `member`，before/after 仅 `monthly_pt_micro` 与 `source`）、提额申请（`quota_request.create` / `quota_request.cancel` / `quota_request.approve` / `quota_request.reject`，目标 `quota_request`，before/after 仅 `requested_pt_micro`、`monthly_pt_micro`、`source`、`status`、`reason`（截断至 200 字符摘要 + `…`）、`note`（截断同上））、配额变更、Org 改名。
- 事件字段：`event_id`、`org_id`、`actor`（`usr_…` | `system` | `ops_admin:<opu_id>`）、`action`、`target`（类型+id）、`before`/`after`、`ip`、`user_agent`、`created_at`。
- **查询返回字段**（Owner/Admin）：`event_id`、`actor`、`action`、`target`、`before`/`after`（脱敏后）、`ip`、`user_agent`（入库截断 ≤512 字节）、`created_at`；`ip`/`user_agent` 对 Owner/Admin 完整返回（本 Org 安全溯源）。客户端 IP 取 Higress `X-Forwarded-For` 最左有效项，缺失回退 `RemoteAddr`。
- **`before`/`after` 按动作白名单脱敏**：只存安全字段（如 Key 的 `name`/`status`/`last4`/`expires_at`，Personal API Key 的 `last4`/`status`/`project_id`，成员的 `role`/`status`，项目的 `name`/`status`，配额四维度，个人额度的 `monthly_pt_micro`/`source`，提额申请的 `requested_pt_micro`/`monthly_pt_micro`/`source`/`status`/`reason`/`note`（理由与备注只存 ≤200 字符摘要），模型字段与价格分项，邀请的 `email` 掩码/`role`/`status`）；**永不写入**密码、会话令牌、邀请/重置令牌、API Key 明文、`Authorization`/`Cookie`/`X-CSRF-Token` 值、body、SSE 帧。邮箱一律掩码为 `a***@example.com`。详见 `docs/operations/audit-and-privacy.md` §1。
- **append-only、不可修改**；保留期 **24 个月**，按 `created_at` 月度分区整分区 `DROP`；append-only 由 DB 权限（应用角色仅 `INSERT`/`SELECT`）+ `BEFORE UPDATE OR DELETE` 触发器双保证。
- 审计写入与业务变更同事务；写入失败则业务回滚返回 500 `internal_error`（不静默丢审计）。

## 10. 待定悬挂点

- #11：控制台信息架构与页面规格（哪些端点对应哪些页面、概览页取数）。
- 用量导出与大范围调用记录查询的性能与上限参数（实现阶段实测后调）。
- ~~`GET /members` 中的 `last_login_at` 是否暴露给 Viewer（隐私细节）——默认只对 Owner/Admin 展示。~~ → 已由 #20 定稿：Owner/Admin 返回该字段，Developer/Viewer 响应中省略（字段不存在）；`GET /ops/api/users`（ops）不受限。审计/隐私细节见 `docs/operations/audit-and-privacy.md`、ADR-0022。
- 内部运维 `/ops` 的路径前缀与 API 契约 → 已由 #19 定稿：`/ops/api`（独立 `ops-api`、独立 `ops_admin` 账号），见 `docs/architecture/ops-console.md`。
