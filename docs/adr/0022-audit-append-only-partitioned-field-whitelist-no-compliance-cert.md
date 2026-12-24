# 审计事件月度分区 + 权限与触发器双保证 append-only、按动作白名单脱敏、Owner/Admin 可见 IP/UA，v1 不做任何合规认证

`audit_events` 与 `ops_audit_events` 按 `created_at` 月度 RANGE 分区、过期整分区 `DROP`（保留 24 个月）；append-only 由数据库双重保证（应用角色仅 `INSERT`/`SELECT`，`BEFORE UPDATE OR DELETE` 触发器 `RAISE EXCEPTION`）；`before`/`after` 按动作白名单只存安全字段，永不写入密码/令牌/API Key 明文或哈希，邮箱在审计中掩码为 `a***@example.com`；`ip`/`user_agent`（截断 512 字节）完整返回给 Owner/Admin（本 Org 安全溯源），客户端 IP 取 Higress `X-Forwarded-For` 最左有效项；`GET /members` 的 `last_login_at` 仅对 Owner/Admin 返回；`call_records` 不加 IP/UA 列、`upstream_error` 白名单 + `redact.Scrub`；会话 30 天、重置令牌 7 天、邀请 90 天后清理；租户删除不删计量与审计事实数据（ADR-0002），数据主体删除 v1 走运维手工 runbook；**v1 不做任何合规认证**（等保/ISO/SOC/GDPR），只写中立的事实性数据处理说明，DPA/隐私政策由业务法务在合同层处理。

## Considered Options

- **`ip`/`user_agent` 只对 Owner 可见或脱敏返回**：隐私最小化更强，但 Owner/Admin 是租户安全责任人，溯源需要原始 IP/UA；完整返回 + 截断入库足够。未采用。
- **只靠应用层不写 UPDATE/DELETE（不设权限/触发器）**：实现最简，但一次误写的迁移或调试 SQL 就能改审计记录。未采用（权限 + 触发器双保证）。
- **不分区、按时间删除**：省去分区管理，但 24 个月审计量大、按时间删除与 `VACUUM` 成本高，且分区 `DROP` 与 #5 计量清理一致。未采用。
- **数据主体删除时级联删除审计/计量**：满足部分“删除权”直觉，但破坏审计与对账事实（ADR-0002/0005/0006）。未采用（按安全保留期保留，runbook 记录请求）。
- **v1 做等保/隐私政策/自助导出删除**：超出 0→1 工程范围，且没有外部强制要求。未采用（明确写「不做认证」）。

## Consequences

- 应用 DB 角色对两张审计表无 `UPDATE`/`DELETE`/`TRUNCATE`；清理/迁移角色单独持有分区 `DROP` 权限；分区不存在时写入失败并告警（不自动建分区）。
- `before`/`after` 写入由按动作白名单序列化（单元测试断言敏感键绝不出现）；审计返回中 `ip`/`user_agent` 完整可见、`user_agent` 入库前截断 512 字节。
- `call_records` 保持无 IP/UA 列；`client_request_id` 原样保存不解析；`upstream_error` 白名单（`type`/`code`/截断 `message` ≤1KB）+ `redact.Scrub`。
- 新增 `T-AUD-01..15` 测试编号（`docs/operations/audit-and-privacy.md` §9、`docs/operations/testing-strategy.md` §3.9），并入 `backend` job。
- 对外文本只做事实说明（数据单一区域、不收集请求内容、不落金额、不主动跨境）；不做合规认证声明。
- 清理任务（`usage` 部署单元）：`sessions`/`ops_sessions` 过期或撤销后 30 天、`password_reset_tokens` 7 天、`invitations` 终态后 90 天、`users` 软删 30 天。
