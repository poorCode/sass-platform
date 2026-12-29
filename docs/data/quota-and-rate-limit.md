# 配额与限流

#4「配额与限流：维度、算法、存储与超限反馈」的产出。上游依赖：#2 领域模型（Quota 挂 Project、UTC 自然月）、#5 计量模型（UsageEvent、estimated）、#7 `/v1` 契约（429 错误码、`x-ratelimit-*`、`Retry-After`、`x-should-retry`）。

## 1. 维度与默认值

| 维度 | 默认值 | 窗口 | 单位 |
|---|---|---|---|
| RPM | 600 | 60 秒滑动窗口 | 请求数 |
| TPM | 200,000 | 60 秒滑动窗口 | tokens |
| 并发数 | 50 | 请求级租约（进行中请求数） | 个 |
| 月度 token 额度 | 10,000,000 | UTC 自然月（每月 1 日 00:00 UTC 重置） | tokens |
| 个人额度（Personal Quota） | 200 pt（`200_000_000` 微 pt） | UTC 自然月 = Quota Period（每月 1 日 00:00 UTC 重置） | pt（1 pt = 1 USD 的整数微单位） |

- 默认值写配置（可按环境覆盖）；未设置 `Quota` 的 Project 继承平台默认值。
- 所有维度**都挂 Project**；v1 不做 Key 级限流/配额（**个人额度例外**：见 ADR-0023，挂在 Membership 上的月度 pt 预算与消费的月度 token 额度、RPM、TPM、并发并列判定，Project 维度仍是全部请求的前提；个人 Key 不额外引入个人级 RPM/TPM/并发，这些仍为 Project 维度）、不做付费套餐/降级层级。
- **不扣预算模型**：`models.pt_multiplier_micro = 0` 的模型调用不扣个人预算（网关跳过该模型调用时的个人 pt 维度检查，仍受 Project 配额约束）；默认倍率 `1.000000` 表示按列表价折算计费（`docs/data/model-catalog.md` §1-§2）。
- Quota 配置落库（Project 1—1 Quota，见 #2）；Redis 只存执行态计数，不是事实源。
- **个人额度（Personal Quota，ADR-0023）**：挂在 **Membership**（`(org_id, user_id)`）上的月度 pt 预算，表 `personal_quotas`（`monthly_pt_micro bigint NOT NULL CHECK (>= 0)`、`updated_by`、`updated_at`，兼容 FK `(org_id, user_id) → memberships`）。**无行 = 继承平台默认个人额度 200 pt（`200_000_000` 微 pt，gateway 与 console-api 各配置一份 `PersonalQuota.DefaultMonthlyPTMicro`，代码默认 200 pt）；显式 `0` = 禁止调用**。生效额度解析：`SELECT monthly_pt_micro FROM personal_quotas WHERE org_id=$1 AND user_id=$2`，无行取默认。已用 pt 以 pt 账本 `usage_costs` 当月 `SUM(pt_micro) WHERE org_id=$1 AND user_id=$2 AND event_time >= 月初 AND event_time < 下月初` 为准（`usage_costs` 由计量消费者在 `usage_events` 同事务写入，见 `docs/data/metering-model.md`）。硬限制：`额度 <= 0`（含显式 `0` = 禁止调用）、`已用 >= 额度` 或 `已用 + 预占 > 额度` 即拒绝后续新请求（`预占 = 0` 时同样按前两条判定，额度 0 不放行）；**降额度不中断进行中请求**；不扣预算模型（`pt_multiplier_micro = 0`）跳过个人额度检查（额度 0 时仍可调用）。个人额度配置缓存键 `quota:personal:cfg:<org_id>:<user_id>`（短 TTL，PG 回源），Owner/Admin 修改额度后删除该键即时生效（`apikey.GatewayCache.InvalidatePersonalQuota`）。控制面读写见 `docs/api/console-api.md` §2.2 / §2.10。

## 2. 判定顺序

`鉴权 →（Project 归档/Org 挂起 403）→ 并发 → RPM → TPM（预占）→ Project 月度 token 额度 → 个人 pt 额度（仅个人 Key 且模型 pt 倍率 > 0）→ 转发`

- 任一维度超限立即返回 429（错误码见 §5），不再检查后续维度。
- 判定与扣减在**单个 Lua 脚本**内完成（检查+扣减原子），多实例共享同一 Redis 状态。

## 3. 算法与 Redis 结构

除个人 pt 维度按 `(org_id, user_id)` 外，其余键按 Project 维度；窗口/时钟统一使用 Redis `TIME`（多实例时钟漂移不影响窗口边界，个人计数键的 UTC 自然月同样由 Redis `TIME` 推导）。

| 维度 | 键 | 结构 | 算法 |
|---|---|---|---|
| RPM | `rl:rpm:<project_id>` | ZSET（member=`request_id`，score=毫秒时间戳） | Lua：`ZREMRANGEBYSCORE` 清理窗口外 → `ZCARD` 判限 → `ZADD` 当前请求 + 设置键过期（窗口 + 余量） |
| TPM | `rl:tpm:<project_id>:<slice>`（60 个 1 秒 slice）+ `rl:tpm:total:<project_id>` | 字符串计数器（INCRBY），每个 slice TTL 120s | Lua：清理过期 slice → 汇总 60 个 slice 判限 → 预占 `INCRBY` 当前 slice 与 total；误差最多 1 个 slice（1s） |
| 并发 | `rl:conc:<project_id>`（整数）+ `rl:conc:lease:<project_id>:<request_id>`（TTL 120s） | 计数器 + 租约键 | Lua：`INCR` 判断是否超上限（超则 `DECR` 并拒绝）→ 写租约键 TTL 120s；请求期间每 30s 心跳续期；请求结束（完成/断连/超时）Lua `DECR` + 删租约键；进程崩溃由租约 TTL 最多 120s 后自然释放 |
| 月度额度 | `quota:month:<project_id>:<yyyymm>` | 字符串计数器（TTL 到月末后 +7 天） | 与 TPM 预占同一 Lua 脚本内检查 `已用 + 预占 > 额度` → 超则拒绝；请求结束按实际做差值校正 |

| 个人 pt 额度 | `quota:personal:<org_id>:<user_id>:<yyyymm>` | 字符串计数器（微 pt，TTL 到月末后 +7 天；UTC 自然月与 Project 月度一致） | 同一 Lua 脚本内第 5 个维度（仅 `Personal && multiplier > 0`）：`额度 <= 0`、`已用 >= 额度` 或 `已用 + 预占 > 额度` → 拒绝并回滚并发/RPM/TPM/Project 月度预占（`预占 = 0` 也拒绝，额度 0 禁止调用）；通过则 `INCRBY` 预占 pt（`预占 = 0` 时不写计数）；请求结束按 `实际 pt − 预占 pt` 差值校正（可为负，计数器下限钳制到 0） |

- **TPM 与月度额度（及个人 pt）是一致的预占/校正口径**：进入时预占，结束按实际 usage 做 `add(actual - reserved)`（可为负）。
- **预占公式**：`reserved = 输入 token 估算 + min(max_completion_tokens, 模型默认输出上限)`；未指定 `max_completion_tokens` 时用模型默认输出上限；输入 token 估算用 #5 的本地 tokenizer 口径。
- **个人 pt 预占公式**（ADR-0023）：`reserved_pt_micro = pt(输入估算 + min(max_completion_tokens, 模型最大输出), 当前生效价格, 请求时快照倍率)`，与 pt 账本同一共享模块 `internal/ptcost`（`Snapshot.ReservePT` → 底层 `ptcalc` 分项 half-up `ListCostMicro` 再 `Discount(list_cost_micro, multiplier_micro)`）。不扣预算模型（倍率 0）、无当前价格版本或 embeddings（无输出）时按同一函数自然得 0 / 仅输入；`multiplier = 0` 时调用方不传个人维度（`AcquireInput.Personal = nil`）就跳过检查（额度 0 也可调用）。`reserved_pt_micro = 0`（如无当前价格版本）时个人维度仍会检查：额度 `0` 或 `已用 >= 额度` 一律拒绝。请求结束时 `actual_pt_micro = Snapshot.ActualPT(实际 usage)`（同一个请求时 Snapshot；含流式/中断/估算路径的实际 usage 或估算 usage），以 `actual − reserved` 差值校正个人计数。
- **月度额度消耗口径**：以 `usage_events.total_tokens` 为准（含 `estimated`）；月度计数与 `usage_events` 每日对账修正（见 §6）。个人额度消耗以 `usage_costs.pt_micro`（pt 账本）为准。
- **降配额**：降低配额不中断进行中的请求，只拒绝后续新请求（个人额度同样：降额只影响新请求的判定，进行中请求的租约释放照常校正计数）。

## 4. 超限反馈

沿用 #7 错误 envelope 与错误码：

| 维度 | HTTP | `code` | `Retry-After` / 其他头 |
|---|---|---|---|
| 并发 | 429 | `concurrency_limit_exceeded` | `Retry-After` 按「最近一个租约预期释放」，无可靠值给最小值 1s；`x-should-retry: true` |
| RPM | 429 | `rate_limit_exceeded` | 按最早释放槽位时间算 `Retry-After` 与 `retry-after-ms`；`x-should-retry: true` |
| TPM | 429 | `rate_limit_exceeded` | 同 RPM（按窗口内最早 token 释放时间） |
| 月度额度 | 429 | `quota_exceeded` | **不给 `Retry-After`**（下月 UTC 1 日才重置）；`x-should-retry: false` |
| 个人 pt 额度 | 429 | `quota_exceeded` | **不给 `Retry-After`**（下月 UTC 1 日才重置）；`x-should-retry: false`；`error.message` 形如 `Personal quota exceeded: monthly personal quota limit is 200 pt`（与 Project 月度 `Monthly token quota exceeded: monthly token quota limit is N` 可区分）；`x-ratelimit-*` 仍为 Project 值 |

- 429 响应带 `x-ratelimit-limit-requests` / `-remaining-requests` / `-reset-requests` 与 `-tokens` 两组头，值为 Project 当前窗口的实时值；`x-ratelimit-reset-*` 用 Go duration 字符串（如 `12s`、`6m0s`、`1h30m0s`）。
- `error.message` 写开发者可读说明，含维度名与限额（如 `Rate limit exceeded: requests per minute limit is 600`）；`param: null`；`request_id` 按 #7。
- 月度额度与个人额度都用 429 `quota_exceeded`，不引入 402；`/v1` 错误码表不变。

## 5. 依赖故障与降级

- **Redis（限流/并发/额度计数）不可用 → fail-open**：放行请求并打点告警（可用性优先于限流精确性）。
  - 与鉴权区分开：鉴权 Redis 失败回源数据库（fail-closed 鉴权，#3 已定），两者不冲突。
- **Redis 恢复后**：月度额度用 `usage_events` 对账修正；个人额度用 `usage_costs` 对账修正；RPM/TPM 滑动窗口自然重建；并发计数泄漏由租约 TTL 兜底。
- 不设付费套餐/降级层级：硬限制就是硬限制。

## 6. 对账与修正

- 每日任务：按 `usage_events` 重新汇总当月 `total_tokens`，与 Redis `quota:month:<project_id>:<yyyymm>` 比较并修正（以 UsageEvent 为准）；差异打点告警。
- TPM 只做短窗口，无需持久化对账；每次请求结束的差值校正保证其与 UsageEvent 一致。
- 个人额度对账（T-PQ-05，`ratelimit.ReconcilePersonalQuota`）：每日任务另按 `(org_id, user_id)` 汇总当月 `usage_costs.pt_micro`（pt 账本，仅 `user_id` 非空的个人调用；忽略 Project API Key 行），与 Redis `quota:personal:<org_id>:<user_id>:<yyyymm>` 计数比较并修正（恢复月末 +7 天 TTL），差异按 `EventReconcileDiff`（含 `OrgID`/`UserID`、差值、比率 `|diff| / max(usage_costs_pt, 1)`）打点告警并记日志；usage 每日任务在 Project 月度对账之后执行，报告写入 `DailyReport.PersonalReconcile`。个人维度计数键与默认 200 pt 见 ADR-0023。

## 7. 配置与审计

- 配额由 **Owner/Admin** 权限语义修改，但 **v1 仅平台内部操作**（内部接口/后台任务，不进公开控制面 API）；控制台只展示当前配额与近 30 天峰值用量（页面在 #11）。
- 配额变更即时生效（更新 DB 为准；Redis 配额配置短 TTL 或变更时删除缓存）；写控制面审计事件（actor、动作、目标 project、前值/后值、时间）。
- Key 级限流：v1 不做，所有限流维度挂 Project（个人额度的 pt 预算按 Membership 维度判定，见 ADR-0023；不按 Key 维度限流）。
- **个人额度配置**：gateway 与 console-api 各配置一份 `PersonalQuota.DefaultMonthlyPTMicro`（代码默认 200 pt = `200_000_000` 微 pt；gateway `etc/gateway.yaml` 与 console-api `etc/console-api.yaml` 均带 `PersonalQuota` 段，配置省略时回退 200 pt；gateway 的 `PersonalQuota` 段另配置 `CacheTTL: 10s`）。网关通过 `PGPersonalQuotaSource` 读取 `personal_quotas`（Redis 缓存键 `quota:personal:cfg:<org_id>:<user_id>` 短 TTL，PG 回源且为权威；无行取默认，显式 `0` = 禁止调用）；Owner/Admin 修改额度或批准提额后删除该缓存键即时生效。个人额度（Personal Quota）不进 `/ops`，由控制面 `/members` 设置（见 `docs/api/console-api.md` §2.2）。

## 8. 悬挂点

- #6：模型默认输出上限（用于预占公式）随模型目录条目提供。
- #10：中间件在 `rest.Server` 中的接入点、Lua 脚本加载与超时、租约心跳的实现。
- #11：控制台展示配额与峰值用量的数据来源。