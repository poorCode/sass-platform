# 限流状态以 Redis 为唯一权威，Lua 原子判定，Redis 故障时 fail-open

RPM、TPM、并发、月度额度的执行态计数全部放 Redis（键按 Project），判定与扣减在单个 Lua 脚本内原子完成；时钟用 Redis `TIME`。限流 Redis 不可用时 **fail-open**（放行并告警），与 #3 的鉴权 fail-closed 区分。v1 无 Key 级限流、无套餐/降级层级。

## Considered Options

- **Redis 故障 fail-closed（全部拒绝，503）**：限流精确性最好，但一次 Redis 抖动就整体拒服，代价大于收益。未采用。
- **go-zero `core/limit` 的 `TokenLimiter` / `PeriodLimit`**：现成原语但只有令牌桶/固定窗口，不满足 RPM/TPM 滑动窗口与并发租约语义，且故障时行为不一。未采用。
- **Key 级保护性限流**：多一层维度与配置，v1 不做。未采用。

## Consequences

- Redis 是数据面限流热路径的必需依赖；不可用时放行并告警，限流短时失效。
- 月度额度以 `usage_events` 为事实源，每日对账修正 Redis 计数；RPM/TPM 窗口自然重建；并发泄漏由 120s 租约 TTL 兜底。
- 新增限流维度必须同样走「单 Lua 检查+扣减」与 Redis `TIME`，不能依赖各网关实例本地时钟。