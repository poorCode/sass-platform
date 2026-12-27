# 审计与隐私合规规格

#20「审计与隐私合规细化：脱敏、可见性、保留边界与合规约束」的产出。上游依赖：#2/ADR-0002（保留期与 append-only）、#8（会话/邀请/审计事件清单）、#9（`/audit-events` 与 `last_login_at` 悬挂点）、#12（日志脱敏与 `client-errors`）、#17（测试编号与门禁）、#18（日志/Tempo 保留、出口 IP 链路）、#19（`ops_audit_events`、`opsctl`、`seed-catalog`）。ADR-0022。

本文件收口审计与隐私的剩余决策，并同步 `docs/api/console-api.md` §9/§10、`docs/architecture/console-identity.md`、`docs/architecture/ops-console.md`、`docs/operations/testing-strategy.md`（§3.9 `T-AUD-*`）。

## 1. 审计事件的字段、脱敏与可见性

### 1.1 两张表

| 表 | 归属 | 主键 | 保留 | 查询 |
|---|---|---|---|---|
| `audit_events`（租户审计） | 每个 Organization 的可见审计 | `event_id`（`aev_` + ULID） | 24 个月 | `GET /console/api/audit-events`（Owner/Admin）、`GET /keys/:id/events`；SQL a |
| `ops_audit_events`（运维审计） | 平台内部操作 | `event_id`（`oae_` + ULID） | 24 个月 | v1 仅 SQL（无 API/UI） |

两表字段一致（`docs/api/console-api.md` §9、`docs/architecture/ops-console.md` §4.6）：`event_id`、`org_id`（租户审计必填；运维审计可空）、`actor`（租户：`usr_…` | `system` | `ops_admin:<opu_id>`；运维：`opu_…` | `system`）、`action`、`target_type`/`target_id`、`before`/`after`（JSON）、`ip`、`user_agent`、`created_at`。

### 1.2 查询返回字段（Owner/Admin）

`GET /audit-events` 与 `GET /keys/:id/events` 返回：`event_id`、`actor`、`action`、`target`（类型 + id）、`before`/`after`（脱敏后）、`ip`、`user_agent`、`created_at`。`org_id` 由会话派生不出现在 URL，响应不必重复返回。

- `ip`、`user_agent` **完整返回**给 Owner/Admin（本 Org 的安全审计数据，用于溯源）；`user_agent` 入库前截断到 **512 字节**。
- 客户端 IP 取法：统一取 Higress 传入的 `X-Forwarded-For` 最左有效项（仅信任集群入口链路；直连 Pod 不可达由 NetworkPolicy 保证，见 `docs/operations/deployment.md` §5），缺失/非法回退 `RemoteAddr` 的 IP。
- 对 Developer/Viewer：`GET /audit-events` 与 `GET /keys/:id/events` 返回 403 `forbidden`（#9 RBAC 已定 Owner/Admin 查看）。

### 1.3 `before`/`after` 白名单（按动作）

**只存安全字段**，按 `action` 白名单序列化（不在白名单的键丢弃，不写 `null` 占位）：

| 动作族 | `before`/`after` 允许键 |
|---|---|
| `api_key.created` / `api_key.rotated` | `name`、`status`、`last4`、`expires_at`（**绝不含明文 `sk-…`**） |
| `api_key.renamed` / `disabled` / `enabled` / `revoked` | `name`、`status`、`last4`、`expires_at` |
| `personal_api_key.create` / `personal_api_key.rotate` | `last4`、`status`、`project_id`（**绝不含明文 `sk-…` 或哈希**） |
| `member.role_changed` / `removed` / `left` | `role`、`status` |
| `invitation.created` / `resent` / `accepted` / `revoked` | `email`（掩码）、`role`、`status`、`expires_at`（**绝不含令牌明文/哈希**） |
| `project.created` / `renamed` / `archived` / `unarchived` / `deleted` | `name`、`status` |
| `quota.updated` | `rpm`、`tpm`、`concurrency`、`monthly_token_quota` |
| `personal_quota.update` | `monthly_pt_micro`、`source`（`set` / `default`；不含其他成员信息） |
| `quota_request.create` / `quota_request.cancel` | `requested_pt_micro`、`status`、`reason`（理由截断为 ≤200 字符摘要 + `…`） |
| `quota_request.approve` / `quota_request.reject` | `requested_pt_micro`、`monthly_pt_micro`、`source`、`status`、`reason`、`note`（理由与备注截断为 ≤200 字符摘要 + `…`；不含申请人邮箱/ID 等其它字段） |
| `org.created` / `renamed` / `suspended` / `resumed` | `name`、`status` |
| `user.disabled` / `enabled` / `password_reset` | `status`（`password_reset` 不含任何密码/令牌） |
| `model.created` / `updated` / `status_changed` / `price_added` | `model_name`、`provider`、`router_model_id`、`modalities`、`context_window`、`max_output_tokens`、`status`、`deprecated_at`、`pt_multiplier_micro`、`effective_from`、`effective_to`、各价格分项（**绝不含价格之外的凭据**） |
| `price` 新增 / `quota` 修改（ops） | 同上字段 |
| `login.succeeded` / `login.failed` / `logout` / `password.changed` / `session.org_switched` | 无（仅动作与目标） |
| `ops_admin.created` / `disabled` / `enabled` / `password_reset`（`opsctl`） | `email`（掩码）、`status` |

**永不写入**（无论动作）：密码（含哈希）、会话令牌明文或哈希、邀请令牌/重置令牌明文或哈希、API Key 明文、`Authorization`/`Cookie`/`X-CSRF-Token` 值、请求/响应 body、SSE 帧、上游原始错误原文。

**邮箱掩码**：`before`/`after` 与对外可见审计中出现的邮箱一律掩码为 `首字符 + *** + @域名`（如 `a***@example.com`；本地部分长度 1 时保留首字符）；完整邮箱只在 `users.email` / `invitations.email` 等业务表与成员/邀请管理接口中按既有 RBAC 可见，不进入审计 `before`/`after`。

### 1.4 写入与失败语义

- 审计写入与业务变更**同事务**（含租户 `audit_events`、`ops_audit_events`）；登录成功/失败等无业务事务的动作单条写入。
- 审计写入失败 → 业务操作回滚并返回 500 `internal_error`（不静默丢审计）。
- 影响租户的 ops 操作双写规则不变（#19 §4.6）：写 `ops_audit_events` + 租户 `audit_events`（`actor=ops_admin:<opu_id>`）；模型/价格变更只进 `ops_audit_events`。

## 2. `last_login_at` 可见性（#9 悬挂点定稿）

- `GET /console/api/members`：**Owner/Admin** 返回 `last_login_at`、`personal_quota`（`monthly_pt_micro`、`used_pt_micro`、`source`）与 `pending_quota_request`（`request_id`、`requested_pt_micro`、`created_at`，仅当该成员有待审批提额申请时出现）；**Developer/Viewer** 响应中这些字段省略（不返回 `null`，字段不存在）。
- `GET /ops/api/users`（ops 跨 Org 查询）不受此限，返回 `last_login_at`。
- 前端成员表对无该字段的角色不渲染「最后登录」列。

## 3. 实现形态：分区、append-only 与索引

### 3.1 月度分区与清理

- `audit_events` 与 `ops_audit_events` 均按 `created_at` 做 **月度 RANGE 分区**（`PARTITION BY RANGE (created_at)`，月分区如 `audit_events_2026_12`）；过期整分区 `DROP`（保留 **24 个月**，从分区结束时刻起算）；清理任务记录删除的分区范围到运维日志；到期前（如到期前 7 天）打运维日志提示。PostgreSQL 要求分区表的每条唯一约束都包含分区键，因此两表主键为 `(event_id, created_at)`（`event_id` 由应用生成全局唯一 ULID，`created_at` 为分区键）。
- 分区管理（创建下月分区）由独立定时任务/迁移脚本完成，分区不存在时写入失败（不自动建分区——运维告警覆盖）。

### 3.2 append-only 的双重保证

1. **数据库权限**：应用 DB 角色对 `audit_events`、`ops_audit_events` 只有 `INSERT`、`SELECT`（迁移/清理角色单独持有 `DROP` 分区权限；应用角色 `REVOKE UPDATE, DELETE, TRUNCATE`）。
2. **触发器兜底**：`BEFORE UPDATE OR DELETE` 触发器 `RAISE EXCEPTION 'append-only table'`（清理用分区 `DROP`，不触发行级触发器）。
- 不提供任何 UPDATE/DELETE 的代码路径；代码评审检查项。

### 3.3 查询索引

- `audit_events`：`(org_id, created_at DESC)`、`(org_id, actor, created_at DESC)`、`(org_id, action, created_at DESC)`、`(org_id, target_type, target_id, created_at DESC)`、`(created_at)`（分区管理）。
- `ops_audit_events`：`(created_at DESC)`、`(target_type, target_id, created_at DESC)`、`(actor, created_at DESC)`。

## 4. 日志、CallRecord 与 `client-errors` 的 PII 边界

### 4.1 `call_records`（不加 IP/UA 列）

- **不加 `ip`/`user_agent` 列**（保持 #5 现状）。
- `client_request_id`：客户端自填的关联串；租户数据、≤512 字符、不解析、不用于定位个人，随 CallRecord 保留 90 天。
- `error_message`：只放平台生成的可读文本，**不透传上游原文**。
- `upstream_error`：只保留白名单键（`type`、`code`、截断后的 `message` ≤ 1KB），写入前过 `redact.Scrub`；不得包含 `Authorization`、API Key、cookie。
- `error_message`、`upstream_error` 二者不得包含 `Authorization` / API Key / cookie（写路径用 `redact.Scrub`，另有单元测试断言）。

### 4.2 应用日志（30 天，`docs/operations/deployment.md` §4）

- 不记 IP/UA（IP/UA 只进审计事件与会话表）；`request_id`、`org_id`、`project_id`、`api_key_id` 为伪名化 ID，可记。
- 不记请求/响应 body、任何 SSE 帧内容、`Authorization`、`Cookie`、`X-CSRF-Token`、密码、邀请/重置令牌、API Key 明文（#12 §2，`redact.Scrub` + 单测）。
- OTel span 属性同样不记 body/凭据/IP/UA；`traceparent` 只做链路关联。

### 4.3 `POST /console/api/client-errors`

- 按白名单只接收 `{route, message ≤ 1KB, stack ≤ 8KB, request_id?, user_agent ≤ 512}`，**忽略多余键**。
- 日志前过 `redact.Scrub`：`sk-`、`Bearer`、cookie 等敏感模式替换为 `[REDACTED]`。
- **不落库、不存 email/姓名/输入内容**；不存 IP/UA（UA 仅作日志字段按 30 天日志保留）；上报失败静默，不影响页面。
- 不接收/不记录请求体全文；`route` 只接受站内路径模式（如 `/keys`），拒绝绝对 URL。

## 5. 短期 PII / 令牌数据的保留与清理

| 数据 | 保留 | 清理 |
|---|---|---|
| `sessions`、`ops_sessions` | 过期或撤销后 **30 天**再删除（便于审计对账） | 定时清理任务 |
| `password_reset_tokens` | 过期或已用后 **7 天**再删除 | 定时清理任务 |
| `invitations` | 已接受/撤销/过期后 **90 天**再删除（或被 Org 硬删级联） | 定时清理任务 |
| `users.email` 等用户元数据 | 用户软删 30 天后硬删（ADR-0002） | 清理任务 |
| `audit_events` / `ops_audit_events` | 24 个月 | 月度分区 `DROP`（§3.1） |
| `call_records` | 90 天 | 月度分区 `DROP`（#5 §7） |
| `usage_events` / `usage_aggregates` / `usage_costs` | 24 个月 | 月度分区 `DROP`（#5 §7） |
| 应用日志 / OTel trace | 30 天 / 14 天 | 采集与 Tempo 保留策略（#18 §4） |

- 清理任务与 #5 §7 的清理作业同一实现（`usage` 部署单元定时任务）；记录清理结果到运维日志。

## 6. 租户删除与数据主体删除请求

### 6.1 对外说明（写进接入文档/隐私说明的文本）

> 删除 Organization / Project 会移除组织与项目元数据（软删 30 天后硬删，API Key 立即失效）。**UsageEvent、UsageAggregate、CallRecord 与审计事件**作为计量与安全审计事实数据，按各自保留期继续保留（UsageEvent/UsageAggregate/审计 24 个月、CallRecord 90 天），不随租户删除而删除；它们不与活租户提供任何服务，仅用于对账与安全审计。

### 6.2 数据主体删除请求

- v1 **不做自助流程**；由平台运维按内部 runbook 处理：在 `/ops` 停用用户、从 Org 移除/退出（#8 生命周期）；用户行软删 30 天后硬删；审计事件保留 24 个月作为安全记录（其中不含密码/令牌，`actor` 为伪名化 `usr_` ID；`before`/`after` 中出现的邮箱已按 §1.3 掩码为 `a***@example.com`）。
- 处理记录写 `ops_audit_events`（`action=privacy.deletion_request`，`actor=opu_…`，`before`/`after` 仅含 `user_id`、`status`）。
- 数据主体删除请求不影响计量事实数据的保留（§6.1）。

## 7. 合规约束与对外承诺

- **v1 不做任何合规认证**：不做等保、ISO 27001、SOC 2、GDPR 认证，不发布营销隐私政策页面（模板/营销官网本就在地图 Out of scope）。
- 文档中只写**中立的事实性数据处理说明**（§6.1 与以下）：
  - 数据存储单一区域（#2 单区域假设；不做多区域/多活）；
  - 不收集请求/响应内容（日志不记 body/SSE 帧；CallRecord 无 body/IP/UA）；
  - 计量事件只存 token 与元数据、不落金额（ADR-0006）；
  - 不主动做跨境数据传输（部署区域即数据所在区域；无跨境复制）。
- 标准 DPA、合规材料、隐私政策文本由业务/法务在合同层面处理，不在 0→1 工程范围。

## 8. `opsctl` 与 `seed-catalog` 的审计

- `opsctl` 直连 PG 的账号管理动作（`ops-admin create|disable|enable|reset-password`）写 `ops_audit_events`：`actor=system`、`action=ops_admin.created` / `ops_admin.disabled` / `ops_admin.enabled` / `ops_admin.password_reset`、`target_type=ops_user`、`target_id=opu_id`、`before`/`after` 仅 `email`（掩码）与 `status`；无 `ip`/`user_agent`（CLI 本地执行）。
- `seed-catalog` 已定 `actor=system`（`docs/operations/deployment.md` §7）；`before`/`after` 按 §1.3 模型白名单。
- 运维 Web 操作（`/ops/api`）的 `ip`/`user_agent` 取法同 §1.2，`user_agent` 截断 512 字节，`before`/`after` 同一白名单。
- `ops_audit_events` 与租户 `audit_events` 的字段级可见性/脱敏与 §1 同一规则。

## 9. 测试与验收（`T-AUD-*`）

追加到 `docs/operations/testing-strategy.md` §3.9：

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-AUD-01 | 集成 | `GET /audit-events` / `GET /keys/:id/events`：Owner/Admin 返回完整字段（含 `ip`、`user_agent` 截断 ≤512、`before`/`after` 白名单）；Developer/Viewer 403 `forbidden` |
| T-AUD-02 | 单元 | `before`/`after` 按动作白名单序列化：禁用键被丢弃；密码/会话令牌/邀请令牌/重置令牌/API Key 明文绝不出现（构造含敏感字段的写入断言） |
| T-AUD-03 | 单元 | 邮箱掩码：`before`/`after` 与审计返回中邮箱一律 `首字符 + *** + @域名`（含本地部分长度 1 的边界） |
| T-AUD-04 | 集成 | 客户端 IP 取 `X-Forwarded-For` 最左有效项；缺失/非法回退 `RemoteAddr`；UA 截断 512 字节；直连 Pod 不可达（NetworkPolicy 检查） |
| T-AUD-05 | 集成 | `audit_events` 与 `ops_audit_events` 月度 RANGE 分区；过期整分区 `DROP`；分区不存在时写入失败并告警；清理记录分区范围 |
| T-AUD-06 | 集成 | append-only 双重保证：应用角色 `UPDATE`/`DELETE`/`TRUNCATE` 被拒；`BEFORE UPDATE OR DELETE` 触发器 `RAISE EXCEPTION`；无代码路径修改/删除审计行 |
| T-AUD-07 | 集成 | 查询索引存在且被使用（`EXPLAIN` 检查 `(org_id, created_at DESC)`、`(org_id, actor, created_at DESC)`、`(org_id, action, created_at DESC)`、`(org_id, target_type, target_id, created_at DESC)`）；`ops_audit_events` 对应索引 |
| T-AUD-08 | 集成 | 审计写入与业务变更同事务；审计写入失败 → 业务回滚 500 `internal_error`；影响租户的 ops 操作双写 `ops_audit_events` + `audit_events`（`actor=ops_admin:<opu_id>`） |
| T-AUD-09 | 集成 | `GET /members`：Owner/Admin 有 `last_login_at`；Developer/Viewer 响应中该字段不存在；`GET /ops/api/users` 不限 |
| T-AUD-10 | 集成 | `call_records` 无 IP/UA 列；`client_request_id` ≤512 原样保存不解析；`error_message` 透传平台文本；`upstream_error` 白名单键 + ≤1KB + `redact.Scrub`；二者不含 `Authorization`/API Key/cookie |
| T-AUD-11 | 集成 | `POST /console/api/client-errors` 白名单收字段、忽略多余键、`redact.Scrub` 脱敏、不落库、不存 email/姓名/输入内容、不存 IP、UA ≤512、`route` 拒绝绝对 URL；上报失败静默 |
| T-AUD-12 | 集成 | 短期 PII 清理：`sessions`/`ops_sessions` 过期或撤销后 30 天删、`password_reset_tokens` 过期/已用后 7 天删、`invitations` 终态后 90 天删、`users` 软删 30 天后硬删；清理结果记录运维日志 |
| T-AUD-13 | 集成 | 租户删除后 `UsageEvent`/`UsageAggregate`/`CallRecord`/`audit_events` 仍存在且按各自保留期保留；数据主体删除 runbook 步骤：`/ops` 停用/移除 → 软删 30 天后硬删 → `ops_audit_events` 记 `privacy.deletion_request` |
| T-AUD-14 | 单元 | `opsctl` 账号动作与 `seed-catalog` 写 `ops_audit_events`（`actor=system`、`before`/`after` 白名单、无 IP/UA）；运维 Web 操作 IP/UA 与脱敏规则同租户 |
| T-AUD-15 | 检查 | 对外说明文本（§6.1）出现在接入文档/隐私说明；文档不含合规认证声明（§7）；应用日志不含 IP/UA 字段与 body/SSE 帧/凭据（T-OBS-02 回归） |

- CI 门禁：`T-AUD-*` 并入 `backend` job 的 `go test -race ./...`（集成项用 PG + Redis Compose）；不新增独立 job。

## 10. 悬挂点

- 具体部署区域（数据所在区域）与跨境判断由 #18 的环境配置落地；本文件只写明不主动跨境复制。
- 隐私说明/DPA 的对外文本由业务/法务定稿；本文件只提供 §6.1 的技术事实文本。
- 数据主体删除 runbook 的命令细节在实现阶段补入 `docs/operations/runbook.md`。
