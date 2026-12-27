# 控制台身份、会话与成员流程

#8「控制台身份、会话与邀请制成员流程」的产出。上游依赖：#2 领域模型（User / Membership / Role / Invitation、Organization 仅平台内部开通）、#7 风格（错误 envelope）。

## 1. 账号模型（`users`）

| 字段 | 说明 |
|---|---|
| `user_id` | `usr_` + ULID |
| `email` | 唯一；小写归一化存储；创建时即视为已验证（只经邀请建立账号） |
| `password_hash` | Argon2id（OWASP 推荐参数，带 per-user salt） |
| `status` | `active` / `disabled` |
| `email_verified_at` | 由邀请流程建立即置值；保留字段以备未来邮箱变更 |
| `created_at` / `updated_at` / `last_login_at` | 时间戳 |

- **密码策略**：最少 **12 位**；不做字符类别复杂度规则；拒绝常见弱密码表与包含邮箱本地部分的密码。
- **账号建立方式：仅邀请**。邀请即验证：邀请绑定邮箱，接受时设置密码并创建账号。**控制台没有「注册」入口，也没有「创建组织」入口**。已有账号接受另一 Org 的邀请时登录后接受，产生第二条 **Membership**。
- 登录失败响应不区分「邮箱不存在 / 密码错」（统一 401 `invalid_credentials`）。

## 2. 邀请流程（`invitations`）

| 字段 | 说明 |
|---|---|
| `inv_id` | `inv_` + ULID |
| `org_id` | 所属 **Organization** |
| `email` | 被邀请邮箱（小写归一化） |
| `role` | 授予的 **Role**（首任 Owner 为 `owner`，后续成员由 Owner/Admin 在四角色中选择） |
| `token_hash` | 一次性邀请令牌的 SHA-256（只存哈希；明文只在创建/重发时展示给邀请人） |
| `invited_by` | 邀请人 user id；平台内部开通为 `system` actor |
| `expires_at` | 默认 **7 天** |
| `status` | `pending` / `accepted` / `revoked` / `expired` |
| `accepted_at` | 接受时间 |

- 同一 Org 对同一邮箱同时只能有一个 `pending` 邀请；再次邀请 = 重发/覆盖令牌。**重发最多 3 次**。
- 邀请链接由 Owner/Admin 复制后自行发给被邀请人（**不依赖邮件通道**）；平台内部开通 Org 时同样由内部操作生成邀请链接。
- 接受流程：`POST /console/auth/accept-invite`（携带令牌）→ 若邮箱无账号则设置密码创建账号并登录（建会话）；若已有账号则需登录后接受；产生 `Membership`。

## 3. 会话机制（`sessions`）

- 登录成功生成 **256-bit 随机不透明会话令牌**；cookie 名加 `__Host-` 前缀、`HttpOnly; Secure; SameSite=Lax`；服务端只存 `SHA-256(token)`。
- `sessions` 表：`session_id`、`token_hash`、`user_id`、`current_org_id`、`created_at`、`last_seen_at`、`idle_expires_at`、`absolute_expires_at`、`revoked_at`、`ip`、`user_agent`。
- **空闲超时 2 小时、绝对过期 12 小时**（可配置），活动时滑动续期。
- **即时撤销**：登出删会话；改密码、账号 `disabled`、被移出当前 Org → 撤销该用户全部会话（或按 Org 撤销）。
- 热路径读 Redis（`session:<sha256>`，TTL = 剩余有效期），写时同步 PG；Redis 不可用回源 PG。
- **不用 JWT**：控制台会话需要即时撤销（见 ADR-0013）。

## 4. 当前组织上下文（`current_org_id`）

- 会话记录带 `current_org_id`；登录后默认选**最近访问的 Org**（无则最早加入的）。
- `POST /console/session/org` 切换当前 Org（校验存在 active **Membership**，写审计）。
- **控制面 API 的 `org_id` 从会话派生，不从请求参数取**（URL 里不出现 org id）——天然避免「传别人的 org_id」整类越权（见 ADR-0014）。
- 用户在当前 Org 被移除/停用 → 若其他 Org 仍有 Membership 则强制切换，否则会话失效。

## 5. CSRF 与浏览器防护

- 所有写操作（POST/PATCH/PUT/DELETE）要求自定义头 `X-CSRF-Token`（与会话绑定的随机值，登录时下发，非 HttpOnly cookie 或登录响应 body，前端放进请求头）——双提交校验；同时校验 `Origin`/`Referer` 与配置站点 origin 一致；不通过 403 `csrf_failed`。
- 控制台 API 只接受 `application/json`，拒绝表单/文本内容类型；`CORS` 默认不开放跨域。
- 响应头：`X-Content-Type-Options: nosniff`、`Referrer-Policy: same-origin`；点击劫持用 `frame-ancestors 'none'`。
- （完整安全模型见 ADR-0014。）

## 6. 成员与角色生命周期

- `memberships`：`mem_id`（`mem_` + ULID）、`user_id`、`org_id`、`role`、`status`（`active`/`removed`）、`joined_at`；唯一键 `(user_id, org_id)`（removed 后重新邀请恢复为 `active`）。
- **角色变更**：Owner/Admin 可改**非 Owner** 成员的角色；**Owner 只能由 Owner 授予/撤销**。
- **至少一名 active Owner**：降级/移除最后一名 Owner 被拒绝 `409 last_owner`。
- **Owner 转移**：Owner 在成员页把另一名成员设为 Owner 后再自行降级（无单独转移接口）。
- **退出**：可自行退出（`removed`）；若是最后一名 Owner 则拒绝。
- **账号停用**：平台运维经 `/ops`（`ops-api`，`POST /ops/api/users/:id/disable`，见 `docs/architecture/ops-console.md`）将 User 置 `disabled`，撤销全部会话，Membership 保留展示，登录拒绝；可用 `/ops` 启用恢复。
- **Personal API Key 的生命周期**（ADR-0023）：归属 Membership（每个 Membership 至多一把未吊销 Key，`pky_` + ULID，只存 SHA-256 哈希与末 4 位），状态机 `active` → `revoked`（终态），无 `disabled` 与到期；所有 active 角色（含 Viewer）可在 `/personal` 自助生成/重置，仅本人可见。签发与重置时绑定组织内按 `(created_at, id)` 最早的 active Project。Membership 被移除/退出后该 Key 鉴权失败但**不**改为 `revoked`；重新接受邀请恢复 Membership 或用 `/ops` 重新启用 User 后自动恢复可用。重置（Key Rotation）原子吊销旧 Key 并新建新 Key，旧 Key 立即失效（无宽限期）。
- **鉴权缓存失效**：Membership 被移除/退出、重新接受邀请、User 停用/启用均调用 `apikey.InvalidateAuthCache` 删除该成员全部 Personal API Key 的 `apikey:auth:<sha256>` 缓存条目（成员移除/退出由 `org.RemoveMember`/`LeaveOrg` 清理，重新接受邀请由 `auth.AcceptInvite` 清理，User 停用/启用由 `ops.setUserStatus` 清理；Project 归档/恢复/删除与 Org 挂起/恢复同步清理绑定/该组织个人 Key 的缓存）；失败只记日志，由 60s 正 TTL 兜底。
- 成员操作权限（Owner/Admin/Developer/Viewer 的矩阵）在 #9 定稿；本节只定生命周期语义。

## 7. 登录安全、二次确认与审计

- **登录失败计数**：同一「邮箱 + IP」组合 **15 分钟内最多 10 次失败**，超限 429 `too_many_attempts` + `Retry-After`（Redis 计数；成功登录清零；不锁定账号，避免被恶意锁死）。
- **敏感操作二次确认**：改密码、删除 Project、移除成员、降级/移除 Owner 要求输入当前密码确认；禁用/吊销 Key、归档 Project 等不要求。
- **忘记密码**：v1 不提供自助流程（不引入邮件通道）；平台运维经 `/ops` 生成一次性重置链接（`POST /ops/api/users/:id/reset-password`，1 小时有效、只存哈希，ops 不见明文密码），用户落控制台 `/reset/[token]` 页面设新密码（`POST /console/api/auth/reset-password`，未登录、按 IP 限流），设密后撤销该用户全部会话并写审计；`POST /console/auth/forgot-password` 端点预留但不启用。见 `docs/architecture/ops-console.md` §4.4。
- **审计事件** `audit_events`：登录成功/失败（不记密码）、登出、邀请创建/重发/接受/撤销、角色变更/成员移除/退出、账号停用、密码修改、会话切换组织、Project 创建/归档/删除、配额变更（#4）、Personal API Key 创建/轮换（`personal_api_key.create` / `personal_api_key.rotate`，before/after 仅 `last4`/`status`/`project_id`，永不含明文）等；字段 `actor`（`usr_…` 或 `system` 或 `ops_admin:<opu_id>`）、`org_id`、动作、目标、`before`/`after`（按动作白名单脱敏，邮箱掩码）、IP、UA（截断 ≤512 字节）、时间。影响租户的内部操作经 `/ops` 执行时双写本表与 `ops_audit_events`（#19）。月度分区、append-only 权限/触发器双保证、查询索引与 `last_login_at` 可见性见 `docs/operations/audit-and-privacy.md` 与 ADR-0022。
- **会话与令牌清理**（#20）：`sessions`/`ops_sessions` 过期或撤销后 30 天、`password_reset_tokens` 过期/已用后 7 天、`invitations` 终态后 90 天由定时任务删除；`users` 软删 30 天后硬删（ADR-0002）。

## 8. 第三方登录 / SSO 扩展点

- 建立 `user_identities` 表（`provider`、`provider_subject`、`user_id`）但 **v1 不写数据、不暴露入口**；登录逻辑不假设只有密码，未来 OIDC/SAML 作为 identity 插入或关联到已有 `email` 账号。v1 不实现 OAuth/SSO。

## 9. 待定悬挂点

- #9：控制面 API 的具体端点、RBAC 权限矩阵、错误码补齐（`invalid_credentials`、`too_many_attempts`、`csrf_failed`、`last_owner`、`invite_expired` 等）。
- #11：登录页、邀请接受页、成员管理页的 UI。
- 邮件通道（邀请/通知/重置密码）：v1 不引入 SMTP。
- `user_identities` 表是否 v1 就建表（还是留到 SSO 票）按实现成本决定。
- 审计/隐私剩余项（`last_login_at` 可见性、`before`/`after` 脱敏、清理保留、合规边界）→ 已由 #20 定稿：`docs/operations/audit-and-privacy.md`、ADR-0022。
