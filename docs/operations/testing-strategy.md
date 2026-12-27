# 测试策略与验收门禁

#17「测试策略与验收门禁：分层、必测清单与 CI」的产出。上游依赖：#3 鉴权与 API Key、#4 配额与限流、#5 计量、#6 模型目录、#7 `/v1` 契约、#8 控制台身份、#9 控制面 API 与 RBAC、#10 数据面网关、#11 控制台 IA、#12 可观测性；工具链基线见 ADR-0018（Go 1.26.12、goctl/go-zero v1.11.0）。前端测试底座来自 `heroui-template` 的 `feat/template-core` 分支（`git@github.com:poorCode/heroui-template.git`）。

本文件是 0→1 实现阶段的验收依据：每张实现票的「验收」字段引用本文件的测试编号（`T-*`）与 CI 门禁（§5）。

## 1. 测试分层与职责

四层全部必选；每个领域的行为必须落到具体自动化测试，不设「人工检查」代替断言；不写只验证 mock 交互调用次数的测试。

| 层 | 范围 | 运行方式 | 依赖 |
|---|---|---|---|
| 单元 | 纯函数 / 纯逻辑 / 单 handler（`httptest`） | `go test ./...`（含 `-race`）、`pnpm test`（Vitest） | 无外部依赖（替身只用于接口边界） |
| 契约（golden） | `docs/api/v1-contract.md` 与 `docs/api/console-api.md` 的样例：SSE 帧字节、错误 envelope、状态码、响应头、RBAC 矩阵 | 并入 Go 单元套件（表驱动 + 字节级 fixture），不引独立契约框架 | 无 |
| 集成 | 真实 handler → 仓储 → PG → Redis Lua/Streams → consumer → 定时任务；含租户隔离回归门禁 | `make test-integration`（Docker Compose 起 PG + Redis，Go 测试用 env 连接） | PG、Redis、假 Router（in-process） |
| E2E | `web/` Playwright 双 viewport（desktop 1440×900 / mobile 390×844，仅 Chromium）；网关黑盒 smoke（真实 `gateway` 二进制 + 假 Router + PG/Redis） | `pnpm test:e2e`；网关黑盒跑在 Go 集成层 | 真实 `console-api` / `gateway`、PG、Redis、假 Router |

- 契约测试是**必选的单元层子集**：`docs/api/v1-contract.md` 与 `docs/api/console-api.md` 中出现的每个样例响应（含 429 头部、流中途 error 帧、`[DONE]`）都要有 golden 断言，契约改动必须先改 fixture。
- 前端不做 React 组件单测（沿用模板约定：Vitest 只测 `src/**/*.test.ts(x)` 中的纯逻辑），交互由 Playwright 覆盖。

## 2. 测试替身与环境

### 2.1 假 Router（共享包 + 薄二进制）

- 包：`backend/internal/testutil/fakerouter`（Go 测试内用 `httptest.Server` 起）；薄命令 `backend/cmd/fakerouter` 供 Compose 内 E2E / 负载脚本使用，同一份场景代码。
- **必选场景**：非流式 200；流式 200（带 usage chunk / 不带 usage chunk）；流中途 error 帧；上游 abrupt close（无 error 帧断流）；慢首字节（超过首字节超时）；帧间空闲超限；400（`code` 属于 #7 表 / 不属于）；401 / 403；404；429（含 `Retry-After`）；500 / 502 / 503 / 504；连接拒绝；连接后挂起不响应。
- **请求记录断言**：假 Router 记录每个请求的头部与 body，供断言「`stream_options.include_usage` 被强制注入」「`model` 替换为 `router_model_id`」「`Authorization` 替换为内部服务凭据头」「`x-request-id` 与 W3C `traceparent` 已转发」「重试时同一 `x-request-id`」。
- 每个场景可配置延迟与 chunk 序列；不依赖真实模型推理。

### 2.2 PG 与 Redis

- 真实容器，替身（miniredis / sqlmock）不用于集成层：Lua 原子性、复合外键、分区 `DROP`、`ON CONFLICT DO NOTHING`、Redis Streams consumer group、Redis `TIME` 都是设计依赖的行为，替身测不出真实语义。
- `backend/docker-compose.test.yml` 提供 `postgres`（含按版本号命名的测试库）与 `redis`；`make test-integration` 负责起停、等待就绪、跑 migration。
- 测试从环境变量读连接地址：`TEST_DATABASE_URL`、`TEST_REDIS_ADDR`（本地默认值与 Compose 一致）；CI 与本地用同一文件，不硬编码地址。
- 每个集成测试自建唯一租户（工厂函数生成 `org_...` / `project_...`），不共享状态、不依赖执行顺序、可并行（`t.Parallel()`）；migration 每套件跑一次。
- **例外（记录在案）**：`console-api/internal/server` 与 `ops-api/internal/server` 的 HTTP 集成测试串行执行（不使用 `t.Parallel()`），因为 go-zero 的 `rest.Server` 注册表（`httpx` 错误处理器 / validator）与 `proc.Shutdown()` 是进程全局状态；各包内测试仍用 `dbtest.TempDB(t)` 隔离数据库与每测试 Redis key。
- **共享测试栈约束**（多测试进程/多 agent 并行共用同一个 Compose PG+Redis）：测试 Redis 客户端一律用 `dbtest.Redis(t)` / `dbtest.RedisAt(t, addr)` / `dbtest.RedisFromConf(t, conf)`（跳过 go-zero 建连时的 1s ping，`NonBlock`），不用裸 `redis.MustNewRedis`（`internal/dbtest/guard_test.go` 守卫）；`dbtest.Open` 每池最多 8 连接；被杀测试遗留超过 30 分钟的 `sass_tmp_*` 库在下次 `NewTempDB` 时清掉，`make compose-clean` 手动清理残留的 `sass_tmp_*` 与 `sass_platform_e2e_*`（保留 `sass_platform_test_v1`）；E2E harness 退出时用 `console-api drop-e2e-db` 删掉自己的 `sass_platform_e2e_*` 库。本地并行跑用 `-p 2` 控制并发。

### 2.3 时间、ID、随机数

- **超时与窗口走配置项**：测试配置用毫秒/秒级窗口（如连接 50ms、首字节 100ms、帧间 100ms、RPM 窗口 1s），不为测试加 `TEST_MODE` 全局开关。
- **注入 `Clock` 接口**（`Now()`）给每日对账、汇总重建、清理任务、会话 TTL 判定等非热路径逻辑；单元测试用假时钟推进。限流 Lua 生产仍用 Redis `TIME`；集成测试用真实 Redis + 短窗口，必要时直接读写 ZSET/slice 断言窗口边界，不在 Lua 内加测试专用时钟参数。
- **ULID 生成器做成可注入函数**：生产用真 ULID，单测用确定性序列断言 `req_` 前缀与格式；集成/E2E 用真实随机，不依赖固定 id。
- 不提供测试后门端点或仅测试可见的生产代码分支。

### 2.4 依赖故障注入（必选集成测试）

通过把依赖地址指向关闭端口、毒化实例或重启容器来验证降级：

| 依赖故障 | 期望（来源） |
|---|---|
| 鉴权 Redis 不可用 | 回源 PG，fail-closed（#3、ADR-0003） |
| 限流 Redis 不可用 | fail-open 放行 + 告警指标打点（#4、ADR-0007） |
| 目录/配额 PG 不可达 | 网关用已加载快照；无快照才 503 `service_unavailable`（ADR-0012） |
| Router 全挂 / 熔断打开 | 503 `service_unavailable` + `Retry-After: 1` + `x-should-retry: true`（#10） |
| `XADD` 失败 | 直写 PG（短重试）；PG 也失败写磁盘 spool；补偿任务重放后 PG 有且仅有一条（ADR-0011） |
| consumer 崩溃/未 ACK | `XAUTOCLAIM` 回收 pending；超重试上限进死信 stream（ADR-0011） |
| 客户端断连 / 上游中途中止 | `status: interrupted` 计量、`estimated` 规则、并发租约释放（#5、#10） |

## 3. 关键领域必测清单与验收标准

每条都是实现票的验收依据；编号在实现票的「验收」字段中引用。

### 3.1 数据面网关（#10、#7、ADR-0010）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-GW-01 | 单元/契约 | 请求管线顺序：RequestID（鉴权前生成，所有响应含 401/429/5xx/流式带 `x-request-id`）→ `X-Client-Request-Id` 校验（非法 400 `invalid_request`，合法回显）→ 鉴权 → 目录校验（404 `model_not_found`）→ 限流 → 转发 |
| T-GW-02 | 契约 | SSE 逐帧原样转发（`data:` 前缀、帧顺序、chunk 字节不变）；客户端未要 usage 时剥离 `choices: []` 的 usage chunk；`[DONE]` 透传；客户端要求 usage 时原样保留 |
| T-GW-03 | 契约 | 流中途错误：发 `data: {"error":{...}}` 帧后关连接、**不发 `[DONE]`**；error 帧带 `request_id` |
| T-GW-04 | 集成 | 超时阶梯：连接 1s、非流式总 300s、流式首字节 60s、帧间空闲 120s、总上限 30min（测试用短值），各自返回对应错误映射 |
| T-GW-05 | 集成 | 重试仅在「尚未从上游收到任何响应字节」时换实例重试 1 次，携带同一 `x-request-id`；收到首字节后 5xx / 流中断不重试 |
| T-GW-06 | 集成 | 每 Router 实例熔断：打开时快速失败 503 `service_unavailable` + `Retry-After: 1` + `x-should-retry: true`；恢复后关闭 |
| T-GW-07 | 契约 | 上游错误映射表全表（`docs/architecture/data-plane-gateway.md` §10）：400 平台码保留 / 其余 400 `invalid_request`；Router 401/403→502 `upstream_error` 不暴露为客户端 401；Router 404/500/502→502 `upstream_error`；Router 429→503 + 透传 `Retry-After`（缺省 1s）；503→503；504→504 `upstream_timeout`；流中途按 error 帧结束 |
| T-GW-08 | 集成 | `POST /v1/chat/completions` 非流式与流式、`POST /v1/embeddings`、`GET /v1/models`（分页 `limit`/`order`/`after`、`first_id`/`last_id`/`has_more`）、`GET /v1/models/:id`；未知路径 404 `not_found`、方法不对 405 `method_not_allowed`；请求体超过上限 413 `request_too_large`（含 chunked 请求） |
| T-GW-09 | 集成 | 请求体只做最小解析（`model`/`stream`/`stream_options`），其余字段原样透传给 Router；`model` 替换为 `router_model_id`；`Authorization` 替换为内部服务凭据；转发带 `x-request-id` + `traceparent`；Router 响应 `x-request-id` 入 `upstream_request_id` |
| T-GW-10 | 集成 | 非流式缺失 `usage` 时按 #5 估算并回填；`estimated=true` 且 `usage_note` 记录原因 |
| T-GW-11 | 集成 | 优雅关闭：SIGTERM 后停止接新请求、已有请求最多 60s、超时强制取消并写 `interrupted` 计量事件；`/healthz` 存活、`/readyz` 预热+依赖可达 |
| T-GW-12 | 集成 | 目录/配额快照热更新：写 PG 后自增 `catalog:version` 网关 1s 内刷新；30s 轮询兜底；刷新失败沿用上次缓存；无缓存 503（ADR-0012） |

### 3.2 配额与限流（#4、ADR-0007/0008、#7）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-QL-01 | 集成 | 判定顺序：鉴权 → 并发 → RPM → TPM → 月度；任一超限立即 429 + 对应 code，不再检查后续维度 |
| T-QL-02 | 集成 | 并发：`INCR` 超限回滚并拒绝 `concurrency_limit_exceeded` + `Retry-After`；租约 TTL 120s；心跳续期；请求结束 `DECR` + 删租约；进程崩溃后租约 TTL 自然释放 |
| T-QL-03 | 集成 | RPM：ZSET 滑动窗口精确判定；窗口外 member 清理；`x-ratelimit-remaining-requests` / `-reset-requests`（Go duration 字符串，如 `12s`、`6m0s`）与 `Retry-After`/`retry-after-ms` 一致 |
| T-QL-04 | 集成 | TPM：60×1s slice 计数与 `rl:tpm:total`；预占公式 `输入估算 + min(max_completion_tokens, 模型默认输出上限)`；结束按实际 usage 差值校正（含负数）；误差最多 1 slice |
| T-QL-05 | 集成 | 月度额度：`quota:month:<project_id>:<yyyymm>` 预占/差值校正；UTC 自然月重置；`quota_exceeded` 返回 429、**无** `Retry-After`、`x-should-retry: false`；消耗以 `usage_events.total_tokens` 为准（含 `estimated`） |
| T-QL-06 | 集成 | 单 Lua 原子性：多实例并发同一 Project 不超发（RPM/TPM/并发/月度各用并发 goroutine 断言不变量）；时钟用 Redis `TIME`，不依赖网关本地时钟 |
| T-QL-07 | 集成 | 429 响应带两组 `x-ratelimit-*`（limit/remaining/reset 的 requests 与 tokens），`error.message` 含维度名与限额，`param: null` |
| T-QL-08 | 集成 | 降配额不中断进行中请求，只拒绝后续新请求；配额变更即时生效（DB 为准，缓存删除/短 TTL） |
| T-QL-09 | 集成 | 每日对账：按 `usage_events` 重算当月 `total_tokens` 修正 Redis，差异打点告警；TPM 无需持久化对账 |

### 3.3 计量与聚合（#5、ADR-0005/0006/0011）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-MT-01 | 集成 | 计量规则表全表（`docs/data/metering-model.md` §2）：成功产生 UsageEvent；平台侧拒绝（401/403/429/400/404/413）不产生、`CallRecord.metered=false`；上游首 token 前失败不产生；已开始生成后中断产生且 `interrupted` |
| T-MT-02 | 集成 | 事件以 `request_id` 幂等：同一事件重复投递 `INSERT ... ON CONFLICT DO NOTHING`；同 `request_id` 不同载荷保留先到者并告警；重复消息不进汇总 |
| T-MT-03 | 集成 | 乱序/迟到事件接受（保留期内），不设水位；汇总为纯加法、仅插入成功时增量 |
| T-MT-04 | 集成 | `XADD` 失败兜底链：直写 PG 短重试 → PG 失败写本地 spool 文件 + 告警 → 补偿任务重放 → PG 有且仅有一条；期间请求照常完成 |
| T-MT-05 | 集成 | consumer group：批量 `XREADGROUP` → 单事务写两张明细 + 增量汇总 → `XACK`；崩溃未 ACK 由 `XAUTOCLAIM` 回收；超重试上限进死信 stream + 告警；不丢不重 |
| T-MT-06 | 集成 | 每日重建：按天从 `usage_events` 全量重算 `usage_aggregates` 并替换（昨日及更早）；重建结果与增量一致 |
| T-MT-07 | 集成 | 保留期清理：`call_records` 90 天、`usage_events`/`usage_aggregates` 24 个月（从桶结束起算）整分区 `DROP`；清理记录分区范围到操作日志；租户删除不删计量数据（ADR-0002） |
| T-MT-08 | 单元 | 估算规则：本地 tokenizer 输入/输出计数；无 tokenizer 回退「字节数 / 4 向上取整」；`estimated=true`、`usage_note` 原因；不调用上游 tokenizer 端点 |
| T-MT-09 | 集成 | 成本计算：按事件时间匹配 `ModelPrice` 半开区间 `[effective_from, effective_to)`，整数微单位；`UsageEvent` 不落金额 |
| T-MT-10 | 集成 | 写入仅追加：对 `usage_events`、`call_records`、`usage_aggregates` 无 UPDATE/DELETE 路径（除分区 DROP 与每日重建替换） |

### 3.4 租户隔离与 RBAC（ADR-0001、#9）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-ISO-01 | 集成（回归门禁） | 跨 Org 访问任何控制面资源一律 404 `not_found`，不泄露存在性：项目、Key、成员、邀请、配额、调用记录、审计事件、导出，逐资源类覆盖 |
| T-ISO-02 | 集成 | 项目级表复合外键 `(org_id, project_id)` 拒绝错误 `org_id`（数据库层） |
| T-ISO-03 | 集成 | `org_id` 只从会话 `current_org_id` 派生；请求参数/URL 传 org id 不生效 |
| T-ISO-04 | 集成 | RBAC 矩阵（`docs/api/console-api.md` §3）逐行逐角色：无权限 403 `forbidden`；角色变更实时生效，不依赖会话旧角色 |
| T-ISO-05 | 集成 | 归档 Project 写操作 409 `project_archived`（控制面）；数据面 Project 归档/Org 挂起返回 403 `project_archived` / `organization_suspended` |
| T-ISO-06 | 单元 | tenant-scoped 仓储：不提供无作用域查询（编译期/接口检查）；所有租户表带 `org_id`（迁移检查清单） |

### 3.5 鉴权、API Key 生命周期与会话（#3、#8、ADR-0003/0013/0014）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-AUTH-01 | 单元 | API Key 格式 `sk-` + 43 位 base62；只存 SHA-256 + last4；明文仅创建/轮换返回一次 |
| T-AUTH-02 | 集成 | Key 状态机 `active ↔ disabled`、`revoked` 终态、`expires_at` 到期鉴权失败但不改状态；错误码 `missing_api_key` / `invalid_api_key` / `api_key_disabled` / `api_key_revoked` / `api_key_expired` 401 |
| T-AUTH-03 | 集成 | 网关鉴权以 Redis 单次 GET 为权威：正缓存 60s / 负缓存 5s；未命中/出错回源 PG fail-closed；状态变更同步删缓存 |
| T-AUTH-04 | 集成 | 每 Project 非吊销 Key 上限 20；轮换=创建新 Key 并立即吊销旧 Key（原子）；无 per-key 作用域 |
| T-AUTH-05 | 集成 | 会话：256-bit 不透明令牌、只存哈希、`__Host-` Cookie `HttpOnly; Secure; SameSite=Lax`；空闲 2h/绝对 12h 滑动续期；登出/改密/停用/移除即时撤销；Redis 不可用回源 PG |
| T-AUTH-06 | 集成 | 邀请：一次性 SHA-256 令牌、7 天过期、重发≤3 次、同 Org 同邮箱仅一个 pending；接受流程（无账号设密码建号并登录 / 已有账号登录后接受）；`last_owner` 409；`invite_expired` 409 |
| T-AUTH-07 | 集成 | CSRF：写操作缺 `X-CSRF-Token` 或 Origin/Referer 不符 → 403 `csrf_failed`；非 JSON Content-Type 拒绝；`client-errors` 不需要登录且按 IP/会话限流、不落库不存 PII |
| T-AUTH-08 | 集成 | 登录失败计数：同「邮箱+IP」15 分钟 10 次 → 429 `too_many_attempts` + `Retry-After`；成功登录清零；统一 401 `invalid_credentials` 不区分邮箱不存在/密码错 |
| T-AUTH-09 | 集成 | 控制面 Idempotency-Key：24h 重放原响应；同 key 不同 body 409 `idempotency_conflict`；创建类 POST 各自覆盖 |

### 3.6 模型目录与定价（#6、ADR-0009/0012）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-CAT-01 | 集成 | `GET /v1/models` 只列 `active` + `deprecated`；`disabled`/`retired` 不列且调用 404 `model_not_found`；`model_name` 全局唯一不可变；分页参数与 `first_id`/`last_id`/`has_more` |
| T-CAT-02 | 单元 | `model_prices` 半开区间 `[effective_from, effective_to)` 不重叠；改价新增一行；不可变；整数微单位 |
| T-CAT-03 | 集成 | 状态机 `active ↔ disabled`、`active → deprecated → active|retired`（终态）；`retired` 前 ≥30 天公告的约束有数据/校验支撑 |
| T-CAT-04 | 集成 | 目录与 Router 每日探测：不一致写告警与运维日志，不在请求路径实时探测；目录为对外唯一来源 |

### 3.7 可观测性（#12、ADR-0017）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-OBS-01 | 单元 | `redact.Scrub` 与 `logx.Sensitive`：构造含 `sk-`、`Bearer`、cookie、密码、邀请令牌的样例断言被替换为 `[REDACTED]`；敏感类型 `MaskSensitive()` |
| T-OBS-02 | 单元 | 日志字段规范对照（`docs/operations/observability.md` §2）：统一字段存在；不记录 body、SSE 帧、Authorization、Cookie、X-CSRF-Token、密码、邀请令牌、API Key 明文；一请求一条摘要日志 |
| T-OBS-03 | 集成 | `request_id` 在鉴权前生成、所有响应与 CallRecord/UsageEvent 一致；`trace_id` 10% 采样且预发/测试 100%（配置项可调）；`traceparent` 跨网关→Router 注入；`trace_id` 不作业务主键 |
| T-OBS-04 | 单元/集成 | 错误目录数据由 `docs/api/v1-contract.md` §5 错误码表生成/校对；调用记录详情展示字段（`request_id` 复制、错误码+中文说明+建议动作、耗时、TTFT、token 快照、`metered`/`usage_note`、上游错误摘要脱敏）；`POST /console/api/client-errors` 落日志+计数器不落库 |

### 3.8 前端（#11 §9、ADR-0016）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-WEB-01 | 单元（Vitest） | Route Config（路由表/标题/激活态/文档标题）；格式化函数（token/时间/耗时/金额）；筛选查询串构造；错误 envelope 解析 |
| T-WEB-02 | E2E（Playwright，双 viewport） | 登录流程（含 429 倒计时、统一凭据错误文案、已登录跳 `/`）；邀请接受（令牌校验/过期/撤销、无账号建号/已有账号登录后接受） |
| T-WEB-03 | E2E | `(app)` shell 会话守卫：未登录访问任一 `(app)` 路由跳 `/login`；导航激活态；每页文档标题 `%s · 模型开放平台`；未匹配路由 `not-found` |
| T-WEB-04 | E2E | 每页空态与主交互：创建 Key 一次性明文 Modal + 复制 + 强制「我已保存」；吊销/禁用/轮换确认；调用记录 `?request_id=` 深链详情（桌面右侧 Sheet、移动全屏）；项目创建/归档/恢复/删除（删除需输当前密码）；成员/邀请流程；切换组织回 `/`；Project 选择器写 `?project=` |
| T-WEB-05 | E2E | RBAC 控制按钮按角色显示/隐藏（Viewer 只读等）；403 无权限提示；401 跳登录；错误态显示 `error.message` + 可复制 `request_id` |
| T-WEB-06 | E2E | 响应式：1440×900 与 390×844 无横向溢出；<768px 侧栏进 312px Sheet；KPI `sm:2/lg:4`、图表 `lg:2`；表格横向滚动；仅中文界面；默认跟随 OS 主题（OS 偏好 dark 时为暗色）；页头有「切换主题」按钮（浅色 / 暗色切换并持久化） |
| T-WEB-07 | 配置检查 | 替换模板 replica 断言与 sample data 测试；删除 `/example` 与 Sample Page 组合后无残留引用 |

### 3.9 审计与隐私边界（#20、ADR-0022）

完整表见 `docs/operations/audit-and-privacy.md` §9：`T-AUD-01..15`（审计查询字段与 IP/UA 截断、`before`/`after` 白名单、邮箱掩码、客户端 IP 取法、月度分区与 `DROP`、append-only 权限/触发器、查询索引、同事务写入与失败回滚、`last_login_at` 可见性、`call_records` PII 边界、`client-errors` 白名单与脱敏、短期 PII 清理、租户删除与数据主体删除、`opsctl`/`seed-catalog` 审计、对外说明与无合规认证检查）。并入 `backend` job 的 `go test -race ./...`。

### 3.10 内部运维页 `/ops`（#19、ADR-0020）

完整表见 `docs/architecture/ops-console.md` §6：`T-OPS-01..11`（身份隔离、ops 会话/CSRF/失败计数、模型状态机与乐观锁、价格半开区间、快照刷新与配额即时生效、Org 开通邀请、Org 挂起/User 停用、密码重置令牌、运维审计双写、E2E、`opsctl` 单测）。`ops-api` 测试并入 `backend` job；`web` E2E 增加 `(ops)` 路由 spec。

### 3.11 个人额度、个人 API Key 与提额申请（ADR-0023）

| 编号 | 层级 | 必测项 |
|---|---|---|
| T-PQ-01 | 集成 | 网关个人 Key 鉴权：仅 `active` → `revoked` 终态（无 `disabled`、无到期，非 active/revoked 状态 → 401 `invalid_api_key`）；active 可用；revoked → 401 `api_key_revoked`；Membership 移除 / User 停用 → 401 `invalid_api_key` 且重新加入/启用后恢复；绑定 Project 归档 → 403 `project_archived`；Org 挂起 → 403 `organization_suspended`；绑定组织最早 active Project；重置后重新绑定；正/负缓存命中与写路径即时失效（重置、成员移除/退出/重新接受、User 停用/启用、Project 归档/恢复/删除、Org 挂起/恢复） |
| T-PQ-02 | 集成 | 网关管线：个人 Key 走 并发 → RPM → TPM → Project 月度 → 个人 pt 的单 Lua 判定；个人额度耗尽（含额度 `0` 禁止调用、`已用 >= 额度` 与零预占路径如无当前价格版本）→ 429 `quota_exceeded`、`x-should-retry: false`、无 `Retry-After`、message 区分 Project 额度与个人额度；绝不返回 402；`pt 倍率 = 0` 跳过个人额度检查（额度 `0` 仍可调用）；`x-ratelimit-*` 仍为 Project 值 |
| T-PQ-03 | 集成 | 预占/校正：reserve pt 公式（`max_completion_tokens` 显式 / 缺省用模型最大输出）、结束按 `实际 pt − 预占 pt` 校正（含负差值、中断/估算路径）、并发 goroutine 不变量、Redis 不可用 fail-open、个人额度缓存失效即时生效、降额不中断进行中请求、网关实际 pt 与 `usage_costs` 账本一致 |
| T-PQ-04 | 集成 | pt 账本：`usage_costs` 与 `usage_events` 同事务写入；`request_id` 幂等；价格版本按事件时间匹配、倍率取事件携带的请求时快照（`pt_multiplier_micro`，缺失时回退写入时模型当前倍率，延迟事件在倍率调整后仍保留请求时倍率）；无价格版本时 `pt_micro = 0`；倍率修改不影响历史行；`usage_events`/`call_records`/`usage_aggregates` 含 `user_id` 维度且每日重建一致；`usage_costs` 月度分区创建/整分区 DROP、append-only 权限/触发器与 24 个月保留（T-MT-07 回归） |
| T-PQ-05 | 集成 | 个人额度对账：每日任务按 `usage_costs` 重算当月 `(org_id, user_id)` 的 pt 并修正 Redis 计数、差异打点 |
| T-PQ-06 | 集成 | 控制面个人 API：`GET/POST /personal/api-key` 与 `rotate`（一次性明文、只存哈希+last4、掩码、无 `expires_at`、已有 Key 409、无 active Project 409、旧 Key 立即失效、Viewer 可用、跨 Org/他人 404/不可见、CSRF、幂等键按 `(org, user)` 隔离、审计白名单不含明文）；`GET /personal/quota`（set/default 来源、0 额度、耗尽态与超支为负的剩余 pt、UTC 月份周期与重置时间、本月 KPI、仅本人数据）；`GET /personal/usage`（小时/天桶、区间合计、按模型桶内拆分与 `by_model` 含缓存命中率 `null` 与占比、`model` 过滤（公开名或内部 id）含 `granularity=day` 单模型趋势、`from < to`、≤30 天跨度（超限 400 `validation_failed` param `to`、消息 `time range must be at most 30 days`）与 `from` 不早于当前时刻 −30 天（`最多可查过去 30 天`，超限 400 `validation_failed` param `from`、消息 `time range must be within the last 30 days`，1 分钟页面时钟差容差）、默认最近 24h/按天、仅本人数据、同 Org 其他成员与其他 Org 隔离、RBAC 任意 active 角色可读、未登录 401）；提额申请（`POST/GET /personal/quota-requests`、`POST /personal/quota-requests/:id/cancel`）：创建 201（`qtr_` + ULID、理由裁剪 1..500）、唯一 `pending` 409 `conflict`、字段校验 400 `validation_failed`（`requested_pt_micro` / `reason`，含小数/字符串/布尔/越界/超长/非字符串类型）、幂等键重放、本人全部申请 `created_at DESC` 游标分页、取消 `pending` → `cancelled`、非 `pending` 409、他人/跨 Org/不存在 404 `not_found`、Viewer 可提交本人申请、CSRF 与未登录 401；审计 `quota_request.create` / `quota_request.cancel`（白名单字段，`reason` 摘要截断） |
| T-PQ-07 | 集成 | 控制面管理与审计：`GET /members` 的 `personal_quota`/`pending_quota_request` 仅 Owner/Admin 可见（Developer/Viewer 省略）；`PATCH /members/:id/personal-quota` 校验（≥0 整数、缺失/null/非数字/非整数/负数/越界 400 `validation_failed` param `monthly_pt_micro`，经 `.api` validate 标签 + 共享 `validate.Parse`，`apperror.ParseError` 将 encoding/json 类型错误映射为 `validation_failed` + 字段名）、仅 Owner/Admin（其余 403）、跨 Org/不存在/已移除 404、写 `personal_quota.update` 审计（白名单 before/after 仅 `monthly_pt_micro`/`source`）、`updated_by`、提交后删除配置缓存 `quota:personal:cfg:<org_id>:<user_id>` 即时生效、降额不中断进行中请求（网关侧 PQ-06）；`GET /quota-requests` 状态过滤（默认 `pending` / `approved` / `rejected` / `cancelled` / `all`）与游标分页；批准/拒绝写审计（`quota_request.approve` / `quota_request.reject` 白名单）并在批准后失效该成员配置缓存 `quota:personal:cfg:<org_id>:<user_id>`；拒绝保留原额度并附可选备注；自审批/自拒绝 403 `forbidden`；非 `pending` 409 `conflict`；跨 Org/不存在 404；Developer/Viewer 访问 `/quota-requests*` 403 |
| T-PQ-08 | 集成 | 模型与运维：`GET /models` 含 `pt_multiplier_micro` 与折后 pt 价（`pt_input_price`/`pt_output_price`/`pt_cache_read_price`，源分项或当前价格版本为 null 时为 null；不暴露未计费的缓存写）、`sort=name|price`（输入价升序、同价按名称、无价格版本排最后，游标含排序键）、`budget=all|non_budget|budget`；`GET /models/summary` 计数（全部可调用模型）与最高/最低输入价（仅统计有当前价格的可调用模型，同价取字典序最小模型名）；`POST/PATCH /ops/api/models` 倍率默认 `1000000`、`0` = 不扣预算、负数及非整数类型（小数/数字字符串/非数字字符串/布尔/越界）400 `validation_failed` param `pt_multiplier_micro`、乐观锁陈旧 409 `conflict`、写 `ops_audit_events`（before/after 含 `pt_multiplier_micro`）、`INCR catalog:version` 且网关 1s 内刷新快照倍率/价格 |
| T-PQ-09 | E2E | Web（1440×900 + 390×844）：`/personal` 的「我的 API Key」生成 → 一次性明文 → 强制确认、掩码展示、重置确认 → 新明文 → 旧 Key 失效、无项目提示；`/models`：KPI 四卡、搜索胶囊（`q`）、预算筛选胶囊（全部 / 不扣预算 / 扣预算）、排序切换（按价格 / 按名称）、模型卡片（原价 USD 与折后 pt 分列、不扣预算标记、上下文/最大输出/模态、无协议徽章）、空态与错误态、导航激活态与文档标题 `模型价格 · 模型开放平台`；`/personal` 额度卡（已用/额度 pt、百分比/超支文案、进度条、启用中/已用尽状态、周期起止与本地时区重置时间、来源提示）与额度规则卡（额度类型/重置时间/超支 429 `quota_exceeded`/计费口径/不扣预算模型）；`/personal` 提额申请（「申请提额」弹窗校验 → 提交 → 待审批状态 + 取消申请确认 → 历史列表状态/备注）；`/members` 个人额度列（Owner/Admin 可见：额度 pt + 本月已用 + 来源标记、待审批申请提示）与设置额度弹窗（输入 pt 校验、成功 Toast + 刷新、按角色可见性：Viewer/Developer 不显示该列与设置额度按钮）；`/members` 提额申请区块（状态筛选胶囊、批准确认 → 额度即时生效、拒绝并填备注、自己的申请按钮禁用并提示、按角色可见性：Viewer/Developer 不显示该区块）；`/personal` 用量与花费（本月 KPI 四卡；范围 Tabs 今天/近 7 天/近 14 天/近 30 天/自定义与 `?range=`/`?from=`/`?to=`/`?granularity=`/`?model=` 写入 URL；今日按小时的「今日花费（按小时）」「今日 Tokens（按小时）」两图卡与各自独立的「总量 / 按模型」切换及模型图例；按模型细分表含模型色点/请求数/TOKENS/缓存命中/花费 pt/占比条；点击模型行 → `?model=` 每日趋势深链（保持当前时间范围，不自动放宽为近 7 天）与「清除模型选择」；图表悬停 tooltip 含「区间合计」；非默认粒度与模型筛选显示「清除筛选」；提额申请历史游标翻页保留查询参数；`/members` 提额申请非默认状态筛选显示「清除筛选」；空态）；无横向溢出、仅中文、浅色 / 暗色主题；提额申请与审批无邮件/站内通知（结果仅在控制台可见） |
| T-PQ-10 | 单元 | pt 计算与舍入、预占公式（`internal/ptcalc.ReservePT`：`max_completion_tokens` 缺省、倍率 0、分项与倍率 half-up 舍入、溢出饱和，且与 `EventPT` 账本口径一致）、`usage_costs`/`usage_events` 舍入一致性；共享 pt 折后价纯函数（`internal/ptcalc`：分项 half-up、倍率 0 与默认 1、无价格版本 nil 保持 nil、整数溢出饱和安全）；Web 纯函数（pt/USD/倍率格式化、折后价展示、比例格式化、缓存命中率、个人用量查询串与范围解析；`personalUsageModel`：pt/占比/缓存命中率格式化、范围预设边界（今天 = 本地时区日初）与 ≤30 天校验、URL 解析与页面 href、桶补齐、总量/按模型图表序列与月 KPI 行） |

## 4. 性能、负载与故障注入

- **依赖故障注入**是必选集成测试，见 §2.4。
- **负载/soak 不进 PR CI**：提供 `scripts/load/`（k6 或 vegeta，脚本与场景矩阵）对 Compose 栈手动/预发布前执行，覆盖网关并发、限流 429 行为、TTFT/延迟基线；不设自动 SLI 门槛（0→1 无稳定基线，避免误报）。执行结果记录在发布检查单，不作为合并门禁。
- 观察阈值（`docs/data/metering-model.md` §1）不通过测试强制执行。

## 5. CI 门禁与分支保护

GitHub Actions（`ubuntu-latest`，仓库已启用 Actions）；两个必跑 job，无路径过滤（仓库小，避免 required check 悬空）：

### 5.1 `backend` job

1. 安装 Go **1.26.12**（与 ADR-0018 一致，`actions/setup-go` 显式版本）、goctl v1.11.0；
2. `gofmt -l .`（非空即失败）→ `go vet ./...` → `go build ./...`；
3. `docker compose -f backend/docker-compose.test.yml up -d --wait`（PG + Redis）；
4. `go test -race ./...`（单元 + 契约 + 集成；测试从 `TEST_DATABASE_URL`、`TEST_REDIS_ADDR` 读连接）；
5. 覆盖率脚本：输出 `go test -cover` 摘要；对 `scripts/ci/coverage-packages.txt` 列出的关键包（单一事实来源，与 `make coverage-gate` 共用；每个包按引入它的 IMP 分批加入，行覆盖率 **≥80%**，不足则 job 失败）检查行覆盖率；其余包只报告。

### 5.2 `web` job

1. 安装 Node 24、pnpm 10（`packageManager: pnpm@10.33.3`，`pnpm install --frozen-lockfile`）；
2. `pnpm lint` → `pnpm typecheck`（`tsc --noEmit`，需先 `pnpm exec next typegen` 或 `pnpm build` 生成 `LayoutProps`）→ `pnpm test`（Vitest，报告覆盖率，不设门槛）→ `pnpm build`；
3. 起依赖（PG + Redis + `console-api` + 假 Router，复用 `backend/docker-compose.test.yml` 或 `web/docker-compose.e2e.yml`）；
4. 运行测试专用 seed 命令写入确定性数据（见 §6）；
5. `pnpm test:e2e`（Playwright Chromium，desktop 1440×900 + mobile 390×844；CI 上 `retries: 2`、`forbidOnly`，`trace: on-first-retry`）。

### 5.3 分支保护（`master`）

- 要求 `backend` 与 `web` 两个 check 通过（`strict` 可选开启）；要求最新提交通过；linear history（squash/rebase 合并）；禁 force push 与删除。
- 本地与 CI 一致性：Go 版本由 `go.mod` 的 `toolchain go1.26.12` 钉住（本机 `GOTOOLCHAIN=auto` 自动切换）；`make test` / `make test-integration` 与 CI 调同一命令序列。

### 5.4 合并前检查清单

- [ ] `backend` 与 `web` 两个 check 绿；
- [ ] 契约变更同步更新 `docs/api/*.md` 与 golden fixture；
- [ ] 新增测试编号已引用到对应领域（§3）或按需增补；
- [ ] 无跳过测试（`t.Skip` / `test.skip` / `it.skip`）未注明原因；
- [ ] 迁移向前兼容（先加列/表再用），旧列下个版本再删。

## 6. Web E2E 细节

- Playwright 仅 Chromium；desktop 1440×900 与 mobile 390×844 两个 project（沿用模板 `playwright.config.ts`，`webServer` 换成本项目构建方式）。
- 后端用**真实 `console-api` + PG/Redis**；测试专用 seed 命令（`console-api` 的 `seed` 子命令或 Compose 启动脚本，仅开发/测试环境、通过显式子命令/环境开关启用，永不进入生产默认行为）写入确定性的 Organization、Owner 用户、Project、API Key、调用记录、用量聚合。
- 登录走真实登录表单；邀请走 seed 产生的邀请令牌；资源名带运行唯一后缀；写操作重的 spec 用 `test.describe.serial`，只读 spec 并行。
- 落地（IMP-13）：`web/scripts/e2e-backend.mjs`（Playwright `webServer`）构建并启动 `console-api`，用测试专用子命令 `console-api seed`（`backend/console-api/internal/seed`，仅显式子命令可达）向专用 E2E 库 `sass_platform_e2e_v1` 写入确定性数据（结果 JSON `web/.e2e/seed.json`；一次性邀请/重置令牌按 viewport × retry 槽位预置）；`web.yml` 起 `backend/docker-compose.test.yml` 并安装 Go 后运行 `pnpm test:e2e`。
- 落地（IMP-16）：`e2e-backend.mjs` 同时构建/启动 `ops-api`（端口 `10001+PLAYWRIGHT_PORT`）；seed 额外写入一个 ops 管理员（`ops_users`，`ops_admin`）及按 (viewport, retry) 槽位隔离的租户目标用户（`ops_users`）、运维专用 Organization/Project（`ops_orgs`/`ops_projects`）；`web/e2e/ops.spec.ts` 覆盖 T-OPS-10（`/ops/login`、模型列表/新建/编辑/状态切换/价格新增、Org 开通一次性邀请链接、Org 挂起/恢复、配额编辑、User 搜索/停用/重置链接一次性展示、401 跳转、CSRF 失败提示、仅中文、浅色 / 暗色主题）。非默认端口使用独立 E2E 库 `sass_platform_e2e_<PLAYWRIGHT_PORT>`，避免并行本地运行共享同一数据库。
- 网关端到端黑盒（真实 `gateway` 二进制 + 假 Router + PG/Redis）放在 Go 集成层，不进 Playwright。

## 7. 验收标准模板（实现票使用）

每张实现票的「验收」字段必须列出：对应的 `T-*` 编号（新增则先在本文件补编号）、CI 门禁通过、必要的 golden fixture 更新。示例：

> 验收：T-GW-01、T-GW-02、T-GW-03、T-GW-07 通过；`backend` job 绿；SSE golden fixture 更新。

## 8. 悬挂点

- ~~`T-AUD-*` 审计与隐私断言待「审计与隐私合规细化」票（#20）落定后补充。~~ → 已定稿：`docs/operations/audit-and-privacy.md` §9。
- 部署/环境细节已由 `docs/operations/deployment.md`（#18）定：预发/生产为 Kubernetes + Helm + Higress Gateway API（ADR-0021）；CI 仍只起 Compose 测试栈。
- 性能基线阈值待负载脚本首次执行后再评估是否升级为自动门槛（v1 不做）。
- 覆盖率关键包清单在实现票拆分时按包名细化（见「实现切片与里程碑」票 #21）。
