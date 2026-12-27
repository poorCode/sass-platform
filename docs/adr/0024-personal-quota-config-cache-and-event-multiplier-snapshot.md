# 个人额度配置走短 TTL Redis 缓存，pt 账本倍率取事件携带的请求时快照

**个人额度配置缓存**：`personal_quotas` 是挂在 Membership（`(org_id, user_id)`）上的可变配置，成员数量随组织增长，不适合放进目录快照（ADR-0012 的「30s 全量快照」），也不适合每请求直查 PG。网关限流器改为通过 `PGPersonalQuotaSource` 按请求读取：Redis 键 `quota:personal:cfg:<org_id>:<user_id>`（短 TTL 10s，值为 `monthly_pt_micro` 字符串）命中即用，未命中或 Redis 出错回源 PG 并回填；无行取 `PersonalQuota.DefaultMonthlyPTMicro`（默认 200 pt），显式 `0` = 禁止调用。控制面 `PATCH /members/:id/personal-quota` 与提额批准提交后删除该键（`ratelimit.InvalidatePersonalQuota`）即时生效。这是对 ADR-0012「配额只走进程内快照、不每请求查 PG」的有意偏离：个人额度按成员可变、不在目录快照范围内，短 TTL + 写后删键把回源限制在冷键与写入后的首个请求。

**pt 账本倍率快照**：`usage_costs.multiplier_micro` 记录的是请求开始时网关目录快照的 pt 倍率，由网关在请求开始时随 `UsageEvent.pt_multiplier_micro`（可选字段，显式 `0` 与缺失可区分）发给计量消费者，与网关个人额度预占/校正使用的倍率一致（ADR-0023）；价格版本仍按事件时间匹配。消费者写入时不再读取实时 `models.pt_multiplier_micro`——只对缺失该字段的旧网关/合成事件回退到写入时模型当前倍率（缺失模型行时倍率 0）。这样迟到、重放或延迟消费的事件在倍率调整后仍保留请求时倍率，不追溯改写历史，也不与网关个人计数漂移。

## Considered Options

- **个人额度放进目录快照（ADR-0012 原样）**：每次修改都要全量重载全部模型/配额快照，且成员级配置随组织人数线性膨胀。未采用。
- **每请求直查 PG（无缓存）**：把成员级配置放进每次调用的热路径，放大 PG 压力。未采用。
- **短 TTL Redis 缓存 + PG 回源 + 写后删键（已采用）**：冷键/Redis 故障时回源 PG（权威），写路径删键保证即时生效；TTL 10s 作为漏删兜底。
- **消费者写入时读取模型当前倍率（ADR-0023 初版）**：迟到/重放事件在倍率调整后写入新倍率，与网关按请求时快照预占/校正的计数不一致。未采用（已改为事件携带请求时倍率，见上）。

## Consequences

- 依赖 Redis 的网关限流器在 Redis 不可用时与既有维度同样 fail-open 并回源 PG（个人额度缓存键缺失/出错不阻塞调用）。
- 个人额度变更从提交到网关生效为「立即（删键）」；若删键失败，最坏 10s 后由 TTL 刷新。
- `UsageEvent` 新增可选字段 `pt_multiplier_micro`；缺少该字段的历史事件仍可写入账本（回退为当前倍率），但新网关始终携带。
- 与 ADR-0012 的偏离仅限个人额度配置缓存；目录/价格/默认 Project 配额仍走目录快照，未改变。
- 相关联：[[0023-personal-quota-and-pt-budget-as-first-class-concepts]]。
