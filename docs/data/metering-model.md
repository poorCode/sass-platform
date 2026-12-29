# 计量与用量数据模型

#5「计量与用量数据模型：事件、聚合与对账口径」的产出。上游依赖：#2 领域模型（append-only / 保留期 / 租户隔离）、#7 `/v1` 契约（request id、错误码、usage chunk、`x-ratelimit-*`）。

## 1. 存储选型

- 全部计量数据落 **PostgreSQL**（与业务库同实例/同库）：`usage_events`、`call_records`、`usage_aggregates`、`usage_costs`（pt 账本，见 §4.4、§6）。
- `usage_events` 与 `call_records` 为 append-only 明细表，按 `event_time` / `recorded_at` 做 **时间范围分区**（月度分区），过期分区直接 `DROP`。
- 不引入 ClickHouse/数仓。观察阈值（写进运行手册）：月请求 > 1 亿 或 汇总查询 P95 > 1s 时再评估分析型存储迁移；迁移边界是「明细可投影到分析库，PG 保留 30 天热明细」。

## 2. 计量规则（哪些调用产生 UsageEvent）

| 场景 | UsageEvent | CallRecord `metered` |
|---|---|---|
| 成功（含流式正常结束） | 产生：实际 usage（输入/输出/缓存） | true |
| 平台侧拒绝：401/403 鉴权、429 限流/配额、400/404/413 校验 | **不产生**（未调用上游） | false |
| 上游在生成第一个 token 之前失败（Router 4xx/5xx、超时） | 不产生 | false |
| 已开始生成后被中断（客户端断连、上游中途断流、平台超时） | **产生**：输入按请求计，输出按已收到/已生成部分计；有上游 usage 用实际值，否则估算并 `estimated=true` | true |

## 3. 估算规则

- 流式请求网关**总是**向上游请求 usage（必要时 `stream_options.include_usage`）；正常路径永远优先用上游 `usage`，客户端未要求时在响应侧剥掉 usage chunk（见 #7）。
- 上游未返回 usage（仅中断/异常路径）时：
  - 输入 tokens：用同款/同家族本地 tokenizer 在请求开始时计数；
  - 输出 tokens：对已收到的 delta 内容累加计数；
  - 无可用 tokenizer 的模型回退为「字节数 / 4 向上取整」；
  - 结果打 `estimated=true`，`CallRecord.usage_note` 记录原因（如 `usage_missing_interrupted`）。
- 不调用上游 tokenizer 端点做二次计算（避免计量链路多一次外部依赖）。

## 4. 表结构

### 4.1 `usage_events`（不可变，append-only）

| 列 | 类型 | 说明 |
|---|---|---|
| `request_id` | text, PK 之一 | `req_` + ULID；与 `event_time` 组成分区表主键（见 §5 幂等键说明） |
| `org_id` | text | 租户冗余（不设强外键，见 ADR-0002） |
| `project_id` | text | 冗余 |
| `api_key_id` | text | 冗余 |
| `user_id` | text, null | 归属成员（仅 **Personal API Key** 调用填写；**Project API Key** 为 NULL，ADR-0023） |
| `model_id` | text | 目录内部 ID |
| `model_name` | text | 对外模型名（快照） |
| `input_tokens` | bigint | 输入 token 数 |
| `output_tokens` | bigint | 输出 token 数 |
| `cache_read_tokens` | bigint | 缓存读取 token 数（默认 0） |
| `total_tokens` | bigint | = input + output（+ 缓存按上游口径不重复计） |
| `estimated` | boolean | 是否估算 |
| `status` | text | `success` / `interrupted` |
| `upstream_usage` | jsonb | 上游原始 usage 对象（审计/对账依据） |
| `event_time` | timestamptz | 请求开始时间（UTC），分区键 |
| `ingested_at` | timestamptz | 入库时间，默认 now() |

索引：`(org_id, project_id, event_time)`、`(project_id, model_id, event_time)`、`(api_key_id, event_time)`、部分索引 `(org_id, user_id, event_time) WHERE user_id IS NOT NULL`。

### 4.2 `call_records`（append-only，保留 90 天）

| 列 | 类型 | 说明 |
|---|---|---|
| `request_id` | text, PK 之一 | 与 UsageEvent 关联键；与 `recorded_at` 组成分区表主键 |
| `org_id`, `project_id`, `api_key_id` | text | 冗余 |
| `user_id` | text, null | 归属成员（仅 **Personal API Key** 调用；**Project API Key** 为 NULL），未计量调用也记录归属 |
| `client_request_id` | text, null | `X-Client-Request-Id` 回显值 |
| `upstream_request_id` | text, null | Router 响应中的 `x-request-id`（若存在），供跨服务对账 |
| `endpoint` | text | `/v1/chat/completions` 等 |
| `stream` | boolean | 是否流式 |
| `model` | text, null | 请求的模型名（校验前可空） |
| `http_status` | int | 响应状态码 |
| `error_code` | text, null | #7 错误码表取值 |
| `error_message` | text, null | 脱敏后的错误说明 |
| `latency_ms` | int | 总耗时 |
| `ttft_ms` | int, null | 首 token 时间（流式） |
| `metered` | boolean | 是否产生 UsageEvent |
| `usage_note` | text, null | 未计量/估算原因（如 `preflight_rejected`、`usage_missing_interrupted`） |
| `token_snapshot` | jsonb, null | 计量 token 快照（与 UsageEvent 一致时的副本） |
| `upstream_error` | jsonb, null | 上游返回错误摘要（脱敏） |
| `recorded_at` | timestamptz | 分区键 |

索引：`(org_id, project_id, recorded_at)`、`(org_id, error_code, recorded_at)`、`(request_id)`（主键）。

### 4.3 `usage_aggregates`（物化，小时 + 天两级）

- 维度：`bucket_start`（timestamptz，桶起始）、`granularity`（`hour` / `day`）、`project_id`、`api_key_id`、`model_id`、`user_id`（`NOT NULL DEFAULT ''`；**Project API Key** 汇总行归属为空串 `''`，个人调用为 `usr_...`）。
- 度量：`requests`、`input_tokens`、`output_tokens`、`cache_read_tokens`、`total_tokens`、`interrupted_requests`、`estimated_events`。
- 唯一键：`(granularity, bucket_start, project_id, api_key_id, model_id, user_id)`（迁移 `000011` 将 `user_id` 纳入主键；增量 upsert 与每日重建按同一维度分组）；同时按 `bucket_start` 月度 RANGE 分区（过期整分区 `DROP`），并冗余 `org_id`（租户表检查清单 T-ISO-06）。索引 `(org_id, user_id, granularity, bucket_start)` 供个人维度查询。
- 既有 Project / Key / Model 维度查询无需按 user 过滤即可跨维度求和，结果不回归。
- 桶用 UTC：小时 = 整点；天 = UTC 自然日（与 #2 月度周期一致）。

### 4.4 `usage_costs`（pt 账本，append-only，按月分区）

| 列 | 类型 | 说明 |
|---|---|---|
| `request_id` | text, PK 之一 | 与 `usage_events` 关联键；与 `event_time` 组成分区表主键（幂等由 `usage_event_keys` 认领保证） |
| `event_time` | timestamptz | 事件时间（UTC），分区键 |
| `org_id`, `project_id`, `api_key_id` | text | 冗余（无外键，ADR-0002） |
| `user_id` | text, null | 归属成员（仅 Personal API Key 调用；Project API Key 为 NULL） |
| `model_id`, `model_name` | text | 目录内部 ID 与对外模型名快照 |
| `list_cost_micro` | bigint | 按事件时间命中的 `ModelPrice` 算出的 USD 列表成本（整数微单位，`>= 0`） |
| `multiplier_micro` | bigint | 请求开始时网关目录快照的 pt 倍率（经事件上的可选 `pt_multiplier_micro` 携带；事件缺失该字段时回退为写入时 `models.pt_multiplier_micro`；`>= 0`；`0` = 不扣预算模型） |
| `pt_micro` | bigint | `round_half_up(list_cost_micro × multiplier_micro / 1e6)`（`>= 0`；倍率 0 或无价格版本时 0） |
| `price_version_id` | text, null | 命中的 `model_prices.id`；无匹配价格版本时为 NULL |
| `created_at` | timestamptz | 入库时间，默认 `now()` |

- 主键 `(request_id, event_time)`，按 `event_time` 月度 RANGE 分区；索引 `(org_id, user_id, event_time)`、`(org_id, event_time)`。
- 与 `usage_events` / `call_records` 相同的 append-only 权限/触发器（应用角色 `sass_app` 仅 `INSERT`/`SELECT`；`BEFORE UPDATE OR DELETE` 与 `TRUNCATE` 触发器）与 24 个月保留（纳入 `internal/partition` 与 `usage/internal/retention` 的表清单）。

## 5. 写入、幂等与乱序

- 两张明细表均以 `request_id` 幂等。**PostgreSQL 要求分区表的每条唯一约束都包含分区键**，因此全局 `UNIQUE(request_id)` 由两张不分区的注册表承载：`usage_event_keys(request_id PK, event_time)` 与 `call_record_keys(request_id PK, recorded_at)`；明细表主键为 `(request_id, <时间列>)`。消费者在一个事务内先认领 `request_id`，认领成功（`INSERT ... ON CONFLICT (request_id) DO NOTHING` 影响 1 行）才写明细、pt 账本与增量汇总：
  `BEGIN; INSERT INTO usage_event_keys (request_id, event_time) VALUES ($1,$2) ON CONFLICT (request_id) DO NOTHING; -- 仅当影响 1 行 INSERT usage_events ...; INSERT usage_costs ...; INSERT call_records ...; UPDATE usage_aggregates ...; COMMIT;`
  注册表键随明细分区清理一并裁剪（保留期一致），应用角色对注册表只有 `INSERT`/`SELECT`（无 UPDATE/DELETE）。重复消息丢弃并计数打点；同 request_id 但载荷不同 → 保留先到者并告警（人工核查）。
- **pt 账本同事务**：`usage_costs` 行与 `usage_events` 在同一事务写入（仅当 `usage_event_keys` 认领成功）；账本写入失败回滚整个事件。`request_id` 幂等保证重复投递不重复写账本。
- **无水位限制**：任何时刻到达的事件都接受（只要 `event_time` 在保留期内）；迟到/乱序不丢弃。
- 汇总为**纯加法**：仅当 UsageEvent 插入成功（非冲突）时对该事件的 `(hour, day)` 桶按 `(granularity, bucket_start, project_id, api_key_id, model_id, user_id)` 做 `INSERT ... ON CONFLICT DO UPDATE` 增量（Project Key 的 `user_id` 为 `''`）。
- **每日重建**：按天从 `usage_events` 全量重算 `usage_aggregates` 的该日桶并替换（drop + swap / 事务内 upsert+delete），作为增量聚合的对账兜底；分组维度含 `user_id`（`COALESCE(user_id, '')`），与增量一致。重建针对「昨日及更早」的桶。

## 6. 价格与成本的关联

- `UsageEvent` **不落金额**，也没有 `price_version_id`（ADR-0006）；查询/对账时按**事件时间**匹配 `ModelPrice` 生效区间计算列表成本：`列表成本 = input_tokens/1e6 × input_price + output_tokens/1e6 × output_price + cache_read_tokens/1e6 × cache_price`（分项 half-up 整数微单位，无 `cache_read_price` 时缓存读贡献 0）。
- **pt 花费在事件发生时快照进 `usage_costs`（ADR-0023、ADR-0024）**：写入 `usage_events` 的同一事务按事件时间匹配价格版本，倍率取事件携带的请求时快照（`UsageEvent.pt_multiplier_micro`，网关在请求开始时从目录快照写入，含显式 `0`；事件缺失该字段时回退为写入时 `models.pt_multiplier_micro`），用共享模块 `internal/ptcost`（`ptcost.PriceVersionAt` 匹配价格版本 + `Snapshot.Ledger`，底座为 `internal/ptcalc` 的纯舍入规则）计算 `list_cost_micro` 与 `pt_micro = round_half_up(list_cost_micro × multiplier_micro / 1e6)`（分项 half-up；倍率 0 → pt 0；无匹配价格版本 → pt 0 且 `price_version_id = NULL`；溢出饱和 `MaxInt64`）。倍率调整只影响之后开始的请求，历史 `usage_costs` 行不变；迟到/重放/延迟写入的事件保留请求时的倍率。
- **pt 快照与网关个人额度一致**：网关在请求开始时从目录快照取得价格版本与 pt 倍率组成一个 `ptcost.Snapshot`，预占（`Snapshot.ReservePT`）、结束时的实际 pt（`Snapshot.ActualPT`，由上游 usage 或中断/估算 usage 计算）与随 `UsageEvent.pt_multiplier_micro` 发往消费者的倍率快照（`Snapshot.MultiplierSnapshot`）都由同一个 Snapshot 产出，并按 `实际 pt − 预占 pt` 校正 Redis 个人计数；计量消费者写入 `usage_costs` 时由 `ptcost.PriceVersionAt` 按事件时间匹配价格版本、由同一 `Snapshot.Ledger` 计算账本行，因此正常路径下 Redis 个人计数与 `usage_costs.pt_micro` 一致，每日对账（T-PQ-05）以账本为准修正残余差异。
- `ModelPrice` 不可变：改价 = 新增版本（生效时间可以是未来）；定价错误更正是新增一个回填生效时间的版本并记审计。
- 为后续计费预留的字段已足够：`model_id`、`model_name`、token 分项、`event_time`、`org_id`/`project_id`/`api_key_id`/`user_id`、`estimated`、`status`。**不预留空的金额列**；接入计费时由计费票另建 billing 表并以 UsageEvent 为事实源（pt 账本即该方向上的 append-only 账本）。

## 7. 保留期清理

- 独立定时任务：`call_records` 90 天、`usage_events` / `usage_aggregates` / `usage_costs` 24 个月（从桶结束时刻起算，过期整分区 `DROP`）。新表 `usage_costs` 与 `usage_events` 同策略：月度分区创建、整分区 DROP、append-only 权限/触发器、纳入 `internal/partition` 策略表与保留期清理清单。
- 明细过期不影响汇总；清理任务记录删除的分区范围到操作日志。
- **来自 ADR-0002**：这些数据不随 Organization / Project 删除而删除。

## 8. 查询、导出与对账口径

- 控制面用量查询 API：按 `project` / `key` / `model` 维度与时间范围聚合；近 7/30 天曲线读小时桶，长周期读天桶；Org 级经 Project 汇总。
- **个人用量查询**（`GET /personal/usage`，ADR-0023）：读 `usage_aggregates` 的 `user_id` 维度（请求 / 输入 / 缓存读 / 总 tokens，按 `org_id` + `user_id` + `granularity` + 桶范围过滤）与 `usage_costs` pt 账本（按 `org_id` + `user_id` + `event_time` 范围，按 `date_trunc` 到 UTC 小时/天桶汇总 `pt_micro`），按桶与 `model_id` 合并；范围上限 **30 天**（RFC 3339 UTC，默认最近 24h）。`by_model.cache_hit_rate = cache_read / (input + cache_read)`（分母 0 时为 null），`share = 模型 pt / 区间 pt`（区间总 pt 0 时为 0）；`covered_models` 为区间内 `usage_aggregates` 有活动的去重模型数。仅返回会话当前用户自身的数据，其他成员与其他 Org 的行永不出现；按模型分组只按 `model_id` 聚合（模型改名不拆行），展示名优先取当前目录名（`models.model_name`），模型行缺失时回退账本快照名。
- **CSV 导出**：与查询同口径的 UsageEvent 级明细，单次上限约 100 万行，超出提示缩小范围（导出异步生成后下载）。
- **对账**：
  - 内部/财务对账口径 = **天级 `usage_aggregates`（UTC 自然日）**；
  - 与 Router 侧 usage 对账 = `request_id` 级明细逐条对齐；
  - 不提供财务结算 API（out of scope，见地图）。
- 所有时间戳 UTC，桶记录桶起始时间；API 时间参数一律 RFC 3339 UTC。

## 9. 悬挂点

- #6：`ModelPrice` 的 `cache_read_tokens` 计价口径（是否区分 cache write）、价格版本生效边界的半开区间约定。
- #4：月度 token 额度消耗以 `usage_events.total_tokens` 为准（含 `estimated`），超限反馈见 #7；配额与计量的一致性（实时计数 vs 异步事件）在 #4 定。
- #10：事件如何从网关异步发出（队列/outbox、重试、丢失兜底）。
