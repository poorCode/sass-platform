# 实现切片与里程碑（0→1）

#21「实现切片与里程碑：0→1 的实现票序列与验收标准」的产出。把全部设计规格（`docs/api/`、`docs/architecture/`、`docs/data/`、`docs/operations/`、`docs/adr/0001–0022`）切成 19 张可实现票、6 个里程碑，并给出每张票的范围、验收（引用 `T-*` 编号）、依赖与 AFK/HITL 判定。

- 实现票在 GitHub issues 上：标题 `IMP-01 … IMP-19`，标签 `ready-for-agent` / `ready-for-human`，GitHub Milestones `M0`–`M5`，blocking 用原生依赖边；issue 编号见 §2 总表的链接。
- 实现票**不是** wayfinder map 的子票（那是决策票）；本文件是索引与单一事实来源。
- 测试编号来自 `docs/operations/testing-strategy.md`（§3）与 `docs/operations/audit-and-privacy.md` §9、`docs/architecture/ops-console.md` §6；CI 门禁见 `testing-strategy.md` §5。

## 1. 里程碑与门槛

| 里程碑 | 含义 | 票 |
|---|---|---|
| **M0 Foundation** | 仓库骨架、数据库、共享库、契约骨架 | IMP-01..04 |
| **M1 Control plane** | 控制面 API：身份/会话 → 组织/成员 → 项目/Key → 查询与审计 | IMP-05..08 |
| **M2 Data plane & metering** | 限流 Lua、网关管线、流式韧性、计量消费者 | IMP-09..12 |
| **M3 Web console** | 前端基座与认证、控制台业务页面 | IMP-13..14 |
| **M4 Ops** | `ops-api` + `opsctl`、`(ops)` 页面 | IMP-15..16 |
| **M5 Observability & deployment** | 可观测性接入、部署与发布、上线演练 | IMP-17..19 |

- **0→1 最小上线集合（15 张）**：IMP-01..15 中除 IMP-16（`(ops)` 页面）与 IMP-19（上线演练）以外的全部，即 F0–F3、C1–C4、G1–G4、W1–W2、O1（`ops-api` + `opsctl`）、X1、X2。上线时模型目录与配额可经 `seed-catalog` 与 SQL 维护，`(ops)` 页面随后补。
- **0→1 完成（19 张）**：最小上线集合 + IMP-16（O2、`(ops)` 页面）+ IMP-19（X3 上线演练）。
- 上线门槛：`docs/operations/deployment.md` §9 部署验收检查单全部勾选；`testing-strategy.md` §5 CI 门禁绿；`T-*` 全编号有归属且有自动化测试。

## 2. 切片总表

| 编号 | 切片 | 里程碑 | 标签 | 阻塞于 | 验收 `T-*` |
|---|---|---|---|---|---|
| [IMP-01](https://github.com/poorCode/sass-platform/issues/22) | F0 仓库骨架与 CI | M0 | ready-for-agent | — | T-WEB-07（模板复制清理） |
| [IMP-02](https://github.com/poorCode/sass-platform/issues/23) | F1 数据库基线与迁移 | M0 | ready-for-agent | F0 | T-ISO-02、T-ISO-06、T-AUD-05、T-AUD-06、T-AUD-07 |
| [IMP-03](https://github.com/poorCode/sass-platform/issues/24) | F2 共享库 | M0 | ready-for-agent | F0 | T-AUD-02、T-AUD-03、T-AUD-04、T-AUD-08、T-OBS-01 |
| [IMP-04](https://github.com/poorCode/sass-platform/issues/25) | F3 契约骨架（`.api` + goctl 生成 + golden fixture 骨架） | M0 | ready-for-agent | F0 | —（`goctl api validate` 通过、生成代码可编译） |
| [IMP-05](https://github.com/poorCode/sass-platform/issues/26) | C1 身份与会话 | M1 | ready-for-agent | F1、F2、F3 | T-AUTH-05、T-AUTH-08、T-ISO-03 |
| [IMP-06](https://github.com/poorCode/sass-platform/issues/27) | C2 组织 / 成员 / 邀请 / RBAC | M1 | ready-for-agent | C1 | T-AUTH-06 |
| [IMP-07](https://github.com/poorCode/sass-platform/issues/28) | C3 项目与 API Key 生命周期 + 幂等键 | M1 | ready-for-agent | C2 | T-AUTH-01、T-AUTH-02、T-AUTH-04、T-AUTH-09、T-ISO-05 |
| [IMP-08](https://github.com/poorCode/sass-platform/issues/29) | C4 用量 / 调用记录 / 导出 / 审计 / 目录读 / client-errors | M1 | ready-for-agent | C3 | T-ISO-01、T-ISO-04、T-AUD-01、T-AUD-09、T-AUD-11、T-AUTH-07 |
| [IMP-09](https://github.com/poorCode/sass-platform/issues/30) | G1 配额与限流 Lua | M2 | ready-for-agent | F1、F2 | T-QL-01..08 |
| [IMP-10](https://github.com/poorCode/sass-platform/issues/31) | G2 网关请求管线（非流式、鉴权、目录、`/v1/models*`、embeddings） | M2 | ready-for-agent | G1、F3 | T-GW-01、T-GW-08、T-GW-09、T-GW-10、T-AUTH-03、T-CAT-01 |
| [IMP-11](https://github.com/poorCode/sass-platform/issues/32) | G3 流式代理与上游韧性 | M2 | ready-for-agent | G2 | T-GW-02..07、T-GW-11、T-GW-12 |
| [IMP-12](https://github.com/poorCode/sass-platform/issues/33) | G4 计量消费者与兜底 | M2 | ready-for-agent | G2 | T-MT-01..10、T-QL-09、T-CAT-04、T-AUD-10、T-AUD-12、T-AUD-13 |
| [IMP-13](https://github.com/poorCode/sass-platform/issues/34) | W1 前端基座 + 认证 + shell + BFF/CSRF | M3 | ready-for-agent | C1、F0 | T-WEB-01、T-WEB-02、T-WEB-03 |
| [IMP-14](https://github.com/poorCode/sass-platform/issues/35) | W2 控制台业务页面 | M3 | ready-for-agent | W1、C4 | T-WEB-04、T-WEB-05、T-WEB-06 |
| [IMP-15](https://github.com/poorCode/sass-platform/issues/36) | O1 `ops-api` + `opsctl` | M4 | ready-for-agent | F1、F2、F3、C1 | T-OPS-01..09、T-OPS-11、T-CAT-02、T-CAT-03、T-AUD-14 |
| [IMP-16](https://github.com/poorCode/sass-platform/issues/37) | O2 `(ops)` 页面 | M4 | ready-for-agent | W1、O1 | T-OPS-10 |
| [IMP-17](https://github.com/poorCode/sass-platform/issues/38) | X1 可观测性接入 | M5 | ready-for-agent | F2、G2 | T-OBS-02、T-OBS-03、T-OBS-04 |
| [IMP-18](https://github.com/poorCode/sass-platform/issues/39) | X2 部署与发布 | M5 | **ready-for-human** | G3、W2、O1、X1 | 部署验收检查单 §9（Helm/Higress/SOPS/监控清单） |
| [IMP-19](https://github.com/poorCode/sass-platform/issues/40) | X3 上线演练 | M5 | **ready-for-human** | X2 | T-AUD-15 + 检查单 §9 全项（负载/canary/回滚演练） |

- **可并行性**：F1、F2、F3 在 F0 后并行；C1→C4 串行链与 G1→G2 链可并行；W1 在 C1 后可开工（W2 需 C4）；O1 在 F3 与 C1 后可并行于 C2–C4。
- **AFK/HITL**：仅 IMP-18、IMP-19 标 `ready-for-human`（需集群、域名、SOPS 私钥、密钥、GitHub Environment 与审批）；其余 17 张 `ready-for-agent`（验收靠自动化测试与 Playwright，见 `testing-strategy.md`）。

## 3. 每张票的范围与验收

### IMP-01 F0 仓库骨架与 CI（M0）

- **范围**：`backend/` 模块结构（`go.mod` `go 1.25.0` + `toolchain go1.26.12`，按 ADR-0018）；`web/` 从 `heroui-template` `feat/template-core` 复制并删除 Sample Page 组合、`/example` 与 replica 断言；`backend/docker-compose.test.yml`（PG + Redis）；`backend/internal/testutil/fakerouter` 包骨架 + `cmd/fakerouter`；GitHub Actions `backend`/`web` 两个 job 占位与 `master` 分支保护脚本；`scripts/load/` 骨架；`Makefile`（`test`/`test-integration`）。
- **验收**：`T-WEB-07`；两个 CI job 在空套件上可跑绿；`make test-integration` 起停 Compose 正常。
- **产出**：`backend/`、`web/`、`.github/workflows/`、`Makefile`、`scripts/load/`。

### IMP-02 F1 数据库基线与迁移（M0）

- **范围**：全部表初始迁移（`backend/migrations/`，`golang-migrate`）：`organizations`、`users`、`memberships`、`invitations`、`sessions`、`user_identities`、`projects`、`api_keys`、`quotas`、`models`、`model_prices`、`usage_events`、`call_records`、`usage_aggregates`、`audit_events`、`ops_audit_events`、`ops_users`、`ops_sessions`、`password_reset_tokens`；复合外键 `(org_id, project_id)`；计量/审计月度分区；`audit_events`/`ops_audit_events` 应用角色权限（仅 `INSERT`/`SELECT`）与 `BEFORE UPDATE OR DELETE` 触发器；查询索引；`migrate` / `seed-catalog` 子命令（Helm hook 见 IMP-18）；分区管理定时任务骨架（`usage` 单元）。
- **验收**：`T-ISO-02`、`T-ISO-06`（schema/迁移检查清单）、`T-AUD-05`、`T-AUD-06`、`T-AUD-07`；迁移在空库与已迁移库上幂等重跑通过；`seed-catalog` 导入 `configs/models.yaml` 并写 `ops_audit_events`（actor=`system`）。
- **产出**：`backend/migrations/*`、`backend/cmd/migrate`、表结构文档对齐检查。

### IMP-03 F2 共享库（M0）

- **范围**：`apperror` + 错误 envelope（#7/#9 code 表）；tenant-scoped 仓储基座（ADR-0001，构造必须传租户上下文，无无作用域查询）；ULID 生成器（可注入）、`Clock` 接口；`redact.Scrub` 与 `logx.Sensitive` 类型；API Key / 令牌 SHA-256 哈希与 last4；游标分页（`limit`/`cursor`/`next_cursor`）；CSRF 中间件（`X-CSRF-Token` + Origin/Referer 双校验）；客户端 IP 解析（Higress `X-Forwarded-For` 最左有效项，回退 `RemoteAddr`）与 UA 截断；审计写入 helper（同事务 + 动作白名单序列化 + 邮箱掩码）；估算器（本地 tokenizer + 字节数/4 回退）与 `estimated`/`usage_note` 常量；`error-catalog` 数据生成器（从 `docs/api/v1-contract.md` §5 生成/校对）。
- **验收**：`T-AUD-02`、`T-AUD-03`、`T-AUD-04`、`T-AUD-08`、`T-OBS-01`；`go test -race ./...` 绿；关键包（`redact`、tenant-scoped 仓储、audit helper、estimator）行覆盖 ≥80%。
- **产出**：`backend/internal/...` 共享包（按 `go-zero` 约定）。

### IMP-04 F3 契约骨架（M0）

- **范围**：`backend/console-api/console-api.api` 与 `backend/ops-api/ops-api.api`（`goctl api validate` 通过；类型/路由/handler/logic 骨架；`--style go_zero` 生成）；golden fixture 目录与骨架（`/v1` 与 `/console/api`/`/ops/api` 样例）；`README.md`/`API.md` 骨架。
- **验收**：`goctl api validate -api ...` 通过；`goctl api go -api ... --style go_zero` 生成代码 `go build ./...` 通过；契约表与 `docs/api/console-api.md`、`docs/architecture/ops-console.md` §4 的端点一一对应。
- **产出**：`.api` 文件、生成的 handler/logic 骨架、golden fixture 目录。

### IMP-05 C1 身份与会话（M1）

- **范围**：`/console/api` 认证/会话端点（`POST /auth/login`、`/auth/logout`、`/auth/accept-invite`、`/auth/change-password`、`/auth/reset-password`、`GET /session`、`POST /session/org`；`/auth/forgot-password` 预留不启用）；`users`/`sessions`（`__Host-` cookie、只存哈希、空闲 2h/绝对 12h、Redis+PG）；登录失败计数（15min/10 次，`too_many_attempts`）；`org_id` 从会话 `current_org_id` 派生（ADR-0014）；`current_org_id` 切换（active Membership 校验 + 写审计）；`password_reset_tokens` 消费（`POST /console/api/auth/reset-password`）。
- **验收**：`T-AUTH-05`、`T-AUTH-08`、`T-ISO-03`；golden 样例（401 错误 envelope、Set-Cookie 属性）；`backend` job 绿。
- **依赖**：IMP-02、IMP-03、IMP-04。

### IMP-06 C2 组织 / 成员 / 邀请 / RBAC（M1）

- **范围**：`GET/PATCH /org`；`GET/POST /invitations`、`POST /invitations/:id/resend`、`DELETE /invitations/:id`；`GET/PATCH/DELETE /members/:id`、`POST /members/leave`；RBAC 中间件与角色矩阵（Owner/Admin/Developer/Viewer）；`last_owner`、`invite_expired`；邀请接受（已有账号登录后接受）；写审计（`before`/`after` 白名单）。
- **验收**：`T-AUTH-06`；`backend` job 绿；错误码 `forbidden`、`last_owner`、`invite_expired`、`conflict` 的 golden 样例。
- **依赖**：IMP-05。

### IMP-07 C3 项目与 API Key 生命周期 + 幂等键（M1）

- **范围**：`GET/POST /projects`、`GET/PATCH /projects/:id`、`archive`/`unarchive`、`DELETE`；`GET/POST /projects/:id/keys`、`PATCH /keys/:id`、`disable`/`enable`/`rotate`、`DELETE /keys/:id`、`GET /keys/:id/events`；Key 明文一次返回、只存 SHA-256+last4；每 Project 20 个非吊销上限；轮换原子操作；`Idempotency-Key`（Redis 24h 重放/`idempotency_conflict`）；归档 Project 写操作 409 `project_archived`；审计。
- **验收**：`T-AUTH-01`、`T-AUTH-02`、`T-AUTH-04`、`T-AUTH-09`、`T-ISO-05`（控制面侧）；golden 样例（Key 创建响应含明文一次、错误 envelope）；`backend` job 绿。
- **依赖**：IMP-06。

### IMP-08 C4 用量 / 调用记录 / 导出 / 审计 / 目录读 / client-errors（M1）

- **范围**：`GET /usage`（粒度 hour|day、维度、筛选、≤366 天）、`GET /usage/summary`、`POST /usage/exports` + `GET /usage/exports/:id`（异步 CSV，~100 万行上限）；`GET /call-records`（过滤、游标、排序白名单、默认 24h）、`GET /call-records/:request_id`（详情含 UsageEvent 定位、上游错误摘要、`usage_note`）；`GET /models`（active+deprecated+当前价格，不暴露 `router_model_id`）；`GET /audit-events`（Owner/Admin，返回字段含 `ip`/`user_agent`、脱敏 `before`/`after`、`before`/`after` 白名单、邮箱掩码）；`GET /members` 的 `last_login_at` 可见性（Owner/Admin 返回，Developer/Viewer 省略）；`POST /client-errors`（白名单收字段、限流、不落库不存 PII）；CSRF 双校验全覆盖。
- **验收**：`T-ISO-01`、`T-ISO-04`、`T-AUD-01`、`T-AUD-09`、`T-AUD-11`、`T-AUTH-07`；golden 样例（审计返回、分页响应）；`backend` job 绿。
- **依赖**：IMP-07。

### IMP-09 G1 配额与限流 Lua（M2）

- **范围**：Redis Lua 单脚本：并发租约（120s TTL、30s 心跳）、RPM ZSET 滑动窗口、TPM 60×1s slice 预占、月度额度 `quota:month:<project_id>:<yyyymm>`；判定顺序（并发 → RPM → TPM → 月度）；Redis `TIME` 时钟；超限 429 三分类与 `x-ratelimit-*`、`Retry-After`/`retry-after-ms`/`x-should-retry`；默认配额配置（RPM 600/TPM 200k/并发 50/月度 10M）；fail-open（Redis 不可用放行 + 指标）；预占公式（输入估算 + min(max_completion_tokens, 模型默认输出上限)）；差值校正；降配额不中断进行中请求。
- **验收**：`T-QL-01..08`；`go test -race ./...`（并发不变量）；关键包行覆盖 ≥80%。
- **依赖**：IMP-02、IMP-03。

### IMP-10 G2 网关请求管线（M2）

- **范围**：`gateway` 的 `rest.Server` 显式路由（`POST /v1/chat/completions`、`POST /v1/embeddings`、`GET /v1/models`、`GET /v1/models/:id`）；RequestID 中间件（鉴权前生成，所有响应带 `x-request-id`）；`X-Client-Request-Id` 校验与回显；API Key 鉴权（Redis 单次 GET + 正缓存 60s/负缓存 5s + PG 回源 fail-closed）；目录校验（active/deprecated，否则 404 `model_not_found`）；最小解析（`model`/`stream`/`stream_options`）+ `MaxBytesReader` 8MB → 413；`/v1/models*` 分页与字段映射；非流式转发与 `usage` 估算回填；`model` → `router_model_id`、`Authorization` → 内部服务凭据、`x-request-id` + `traceparent` 转发；`/healthz`、`/readyz`；路由白名单外 404/405。
- **验收**：`T-GW-01`、`T-GW-08`、`T-GW-09`、`T-GW-10`、`T-AUTH-03`、`T-CAT-01`；契约 golden（SSE 样例、错误 envelope、`/v1/models` 响应）；`backend` job 绿。
- **依赖**：IMP-09、IMP-04。

### IMP-11 G3 流式代理与上游韧性（M2）

- **范围**：SSE 逐帧转发（`include_usage` 强制注入、usage chunk 剥离/保留、`[DONE]` 透传）、TTFT、流中途错误帧、客户端断连取消；超时阶梯（连接 1s、非流式 300s、首字节 60s、帧间 120s、总 30min，可配置）；重试仅首字节前 1 次（同 `x-request-id`）；每实例 `core/breaker`；连接池（`MaxIdleConnsPerHost=100`、`MaxConnsPerHost=500`、`IdleConnTimeout=90s`、HTTP/1.1）；上游错误映射表全表；目录/配额快照热更新（30s 刷新 + Redis `catalog:version` 1s 比对 + 无缓存 503）；优雅关闭（SIGTERM → 摘流量 → 60s 窗口 → interrupted 计量）；请求体 413 等。
- **验收**：`T-GW-02..07`、`T-GW-11`、`T-GW-12`；假 Router 全场景覆盖；`backend` job 绿。
- **依赖**：IMP-10。

### IMP-12 G4 计量消费者与兜底（M2）

- **范围**：网关结束组装 UsageEvent + CallRecord → `XADD metering:events`；`XADD` 失败直写 PG（短重试）→ 失败写本地 spool 文件 + 告警 → 补偿重放；`usage` 消费者（consumer group、`XREADGROUP` 批量、单事务 `INSERT ... ON CONFLICT DO NOTHING` 两张明细 + 仅插入成功时增量汇总、`XACK`、`XAUTOCLAIM`、超重试上限死信 stream + 告警）；每日重建（昨日及更早）；每日月度额度对账修正；保留期清理（`call_records` 90 天、`usage_events`/`usage_aggregates` 24 个月、`sessions` 30 天、`password_reset_tokens` 7 天、`invitations` 90 天、`users` 软删 30 天）；模型目录与 Router 每日探测（不一致告警 + 运维日志）；估算规则、成本计算（价格半开区间、整数微单位）、`call_records.upstream_error` 白名单 + `redact.Scrub`；计量规则表（中断/估算/不产生）。
- **验收**：`T-MT-01..10`、`T-QL-09`、`T-CAT-04`、`T-AUD-10`、`T-AUD-12`、`T-AUD-13`；故障注入（§2.4）全表；`backend` job 绿。
- **依赖**：IMP-10。

### IMP-13 W1 前端基座 + 认证 + shell + BFF/CSRF（M3）

- **范围**：`web/` 的 Route Config（8 条路由）、`(auth)` 路由（`/login`、`/invite/[token]`、`/reset/[token]`）、`(app)` 布局与 `AppShell`（Sidebar User Block、AppHeader Project 选择器）、Next.js `rewrites`（`/console/api` → `CONSOLE_API_URL` + `/ops/api` → `OPS_API_URL` 占位）、Server Component 取数（`lib/session.ts`、`lib/api.ts`、401 → `redirect('/login')`）、`SessionProvider`（CSRF token）、`(auth)` 页、Vitest 纯逻辑（T-WEB-01）、Playwright 双 viewport 配置（desktop 1440×900 + mobile 390×844）、错误上报（`app/error.tsx` + `window.onerror` → `POST /console/api/client-errors` 去重）。
- **验收**：`T-WEB-01`、`T-WEB-02`、`T-WEB-03`；`web` job 绿（lint/typecheck/vitest/build/E2E 登录与守卫 spec）。
- **依赖**：IMP-05、IMP-01。

### IMP-14 W2 控制台业务页面（M3）

- **范围**：`/` 概览、`/keys`（一次性明文 Modal + 强制确认、轮换、吊销确认）、`/usage`（筛选、KPI、趋势图、模型排行、CSV 导出进度）、`/logs`（筛选、游标分页、`?request_id=` 深链详情 Sheet/全屏）、`/projects`（新建/改名/归档/恢复/删除输当前密码）、`/members`（成员/邀请/组织、邀请链接一次性展示、切换组织）、`/docs`（静态接入文档 + 错误码表 + 模型与价格）；状态约定（骨架/空态/错误内联 + 可复制 `request_id`/Toast）；RBAC 按角色显示/隐藏。
- **验收**：`T-WEB-04`、`T-WEB-05`、`T-WEB-06`；`web` job 绿（E2E 双 viewport + seed 数据）。
- **依赖**：IMP-13、IMP-08。

### IMP-15 O1 `ops-api` + `opsctl`（M4）

- **范围**：`backend/ops-api/`（独立二进制与 `etc/ops-api.yaml`）：`ops_users`/`ops_sessions`（`__Host-ops_session`、空闲 30min/绝对 8h、Redis+PG）、登录失败计数、CSRF；全部 `/ops/api` 端点（auth；models 列表/新建/编辑/状态切换/价格版本；orgs 开通/挂起/恢复/项目列表；projects quota 读/写；users 搜索/停用/启用/重置密码）；状态机（`retired` 30 天约束 `retire_too_early`、`invalid_state_transition`）、`model_name` 不可变、乐观锁 `conflict`、价格半开区间相邻 `effective_to` 重算、写后 `INCR catalog:version`；运维审计 `ops_audit_events` + 影响租户操作双写 `audit_events`（`actor=ops_admin:<opu_id>`）；`opsctl`（`ops-admin create|list|disable|enable|reset-password`、`canary add|remove|list`，直连 PG，写 `ops_audit_events`）；`password_reset_tokens` 生成。
- **验收**：`T-OPS-01..09`、`T-OPS-11`、`T-CAT-02`、`T-CAT-03`、`T-AUD-14`；`backend` job 绿。
- **依赖**：IMP-02、IMP-03、IMP-04、IMP-05。

### IMP-16 O2 `(ops)` 页面（M4）

- **范围**：`web/` 的 `(ops)` 路由组（`/ops/login`、`/ops`/`/ops/models`、`/ops/models/new`、`/ops/models/[id]`、`/ops/orgs`、`/ops/orgs/[id]`、`/ops/users`）；极简 layout（无 `AppShell`）；`GET /ops/api/session` 守卫 401 → `/ops/login`；每个页面的列表/表单/确认弹窗/一次性展示（邀请链接、重置链接）/状态与错误约定；仅中文、仅 light。
- **验收**：`T-OPS-10`（Playwright 双 viewport，仅内网/CI）。
- **依赖**：IMP-13、IMP-15。

### IMP-17 X1 可观测性接入（M5）

- **范围**：四 Go 服务统一 `logx` JSON 日志字段（`docs/operations/observability.md` §2）与一请求一条摘要日志；`DevServer` 显式 `Port: 6060`/`EnableMetrics: true`/`EnablePprof: false`；Prometheus 业务指标（数据面/Router/计量/控制面/基础设施）；OTel 全链路（`traceparent` 注入、span 划分、`request_id` 与 `trace_id` 分离、采样率配置、`otlpgrpc`）；`error-catalog` 数据接入 `/docs` 与调用记录详情；脱敏 helper 回归（T-OBS-01 已在 F2）；日志/追踪不记 body/SSE 帧/凭据。
- **验收**：`T-OBS-02`、`T-OBS-03`、`T-OBS-04`；`/metrics` 只在内网端口、pprof 关闭；`backend` job 绿。
- **依赖**：IMP-03、IMP-10。

### IMP-18 X2 部署与发布（M5，**ready-for-human**）

- **范围**：`deploy/helm/sass-platform/`（五个 Deployment + `migrate` Job、values-staging/prod、HPA/PDB/NetworkPolicy、`terminationGracePeriodSeconds: 75`）；Higress Gateway API 清单（公网 Gateway：`api.<domain>` 路径白名单 + `timeouts.request: 35m` + 不配置 `retry`、`console.<domain>` → `web`；内网 Gateway：`ops.<domain>` → `web`；HTTP→HTTPS 301；TLS 证书 Secret）；`deploy/secrets/<env>.enc.yaml`（SOPS+age）与 `values-<env>.yaml`（`CONSOLE_API_URL`/`OPS_API_URL`/`OTEL_*`/`CANARY_*` 等）；`deploy/monitoring/`（prometheus-rules 带 `runbook_url`、Alertmanager IM webhook、Grafana dashboards、Tempo/OTel Collector）；GitHub Actions `release` workflow（GHCR 5 镜像、staging 自动部署、prod `workflow_dispatch` + required reviewers 同 SHA 晋升）；`gateway-canary` Deployment 与 `canary:projects` 载体；`migrate` pre-upgrade hook + `seed-catalog`。
- **验收**：`docs/operations/deployment.md` §9 部署验收检查单逐项通过（公网 `/ops` 404、SSE 不被截断、`/metrics` 内网、日志/trace 落点、告警路由、migrate/seed、首 ops 账号、SOPS 注入、HPA/PDB/NetworkPolicy、canary 演练、回滚演练）；Helm lint/render 无错误。
- **依赖**：IMP-11、IMP-14、IMP-15、IMP-17。

### IMP-19 X3 上线演练（M5，**ready-for-human**）

- **范围**：在 staging 跑 `scripts/load/` 负载脚本（网关并发、限流 429、TTFT/延迟基线）并记录结果；生产晋升演练（同 SHA staging → prod）；`gateway-canary` 灰度演练（加入一个 Project → 观察 15–30 分钟指标 → 清空）；`helm rollback` / 重跑上一 SHA 回滚演练；SOPS 密钥轮换演练；`migrate` 失败处理演练；数据主体删除 runbook 命令补全到 `docs/operations/runbook.md`；部署验收检查单全项勾选与归档。
- **验收**：`T-AUD-15`（对外说明文本与无合规认证检查）；`deployment.md` §9 全项勾选；负载/演练报告入库（`docs/operations/` 下或发布记录）；runbook 命令细节补齐。
- **依赖**：IMP-18。

## 4. 测试编号覆盖核对

全部 87 个 `T-*` 编号各归属唯一一张票（`T-*` 源表：`docs/operations/testing-strategy.md` §3、`docs/operations/audit-and-privacy.md` §9、`docs/architecture/ops-console.md` §6）：

- IMP-01：`T-WEB-07`
- IMP-02：`T-ISO-02`、`T-ISO-06`、`T-AUD-05`、`T-AUD-06`、`T-AUD-07`
- IMP-03：`T-AUD-02`、`T-AUD-03`、`T-AUD-04`、`T-AUD-08`、`T-OBS-01`
- IMP-05：`T-AUTH-05`、`T-AUTH-08`、`T-ISO-03`
- IMP-06：`T-AUTH-06`
- IMP-07：`T-AUTH-01`、`T-AUTH-02`、`T-AUTH-04`、`T-AUTH-09`、`T-ISO-05`
- IMP-08：`T-ISO-01`、`T-ISO-04`、`T-AUD-01`、`T-AUD-09`、`T-AUD-11`、`T-AUTH-07`
- IMP-09：`T-QL-01`、`T-QL-02`、`T-QL-03`、`T-QL-04`、`T-QL-05`、`T-QL-06`、`T-QL-07`、`T-QL-08`
- IMP-10：`T-GW-01`、`T-GW-08`、`T-GW-09`、`T-GW-10`、`T-AUTH-03`、`T-CAT-01`
- IMP-11：`T-GW-02`、`T-GW-03`、`T-GW-04`、`T-GW-05`、`T-GW-06`、`T-GW-07`、`T-GW-11`、`T-GW-12`
- IMP-12：`T-MT-01`、`T-MT-02`、`T-MT-03`、`T-MT-04`、`T-MT-05`、`T-MT-06`、`T-MT-07`、`T-MT-08`、`T-MT-09`、`T-MT-10`、`T-QL-09`、`T-CAT-04`、`T-AUD-10`、`T-AUD-12`、`T-AUD-13`
- IMP-13：`T-WEB-01`、`T-WEB-02`、`T-WEB-03`
- IMP-14：`T-WEB-04`、`T-WEB-05`、`T-WEB-06`
- IMP-15：`T-OPS-01`、`T-OPS-02`、`T-OPS-03`、`T-OPS-04`、`T-OPS-05`、`T-OPS-06`、`T-OPS-07`、`T-OPS-08`、`T-OPS-09`、`T-OPS-11`、`T-CAT-02`、`T-CAT-03`、`T-AUD-14`
- IMP-16：`T-OPS-10`
- IMP-17：`T-OBS-02`、`T-OBS-03`、`T-OBS-04`
- IMP-19：`T-AUD-15`

- IMP-04、IMP-18 无直接 `T-*` 编号：分别以 `goctl api validate` + 生成代码编译、`deployment.md` §9 检查单为验收。

## 5. 残留「Not yet specified」的处理（#21 定稿）

- **可观测性运维落地细节**（Grafana dashboard JSON、runbook 命令细节）：#18 已定 `deploy/monitoring/` 配置即代码与告警渠道；Grafana/Alertmanager 清单归 IMP-18，指标/错误目录归 IMP-17，runbook 命令细节归 IMP-19。从地图的 `Not yet specified` 移除。
- **Router 侧是否接 OTel**：跨团队外部依赖，不由本平台决定；#12 已写明「不接则 `router.forward` span 结束于网关」。移入地图 `Out of scope`（外部依赖）。

## 6. 悬挂点

- 各实现票的细节（具体 Go 包名、文件布局、URL 参数边界）在实现时按对应设计文档与 `go-zero` 约定落地（`CLAUDE.md`、`.ai-context/zero-skills/SKILL.md`）。
- 覆盖率关键包的具体包名在 IMP-02/IMP-03/IMP-09/IMP-10/IMP-12/IMP-15 实现时按包名细化（`testing-strategy.md` §5.1）。
- 生产域名、集群、SOPS 私钥、GHCR 权限与 GitHub Environment 配置在 IMP-18 实现前准备（`deployment.md` §11）。
