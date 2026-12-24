# 计量与调用数据 append-only 且生命周期独立于租户元数据

**UsageEvent**、**UsageAggregate**、**CallRecord** 是 append-only 事实数据，不随 **Organization** / **Project** 的删除或归档而删除，只受保留策略约束（**CallRecord** 90 天，**UsageEvent** / **UsageAggregate** 24 个月）；租户元数据（Organization / Project / Membership / API Key）软删 30 天后硬删。

## Considered Options

- **随租户/项目级联删除**：实现简单，但会丢失已发生用量的对账依据；未来计费、退款、对账都依赖这些事实。未采用。
- **只软删不自动硬删**：数据无限增长且与保留策略矛盾。未采用。

## Consequences

- 计量数据不能依赖外键强制引用已硬删的租户行；需冗余保存 `org_id` / `project_id` / `key_id` / 模型 id 等标识，或使用弱外键。
- 控制台的用量与调用记录查询在项目已删后可能查不到（按租户作用域不可见），但数据仍在库中，供对账用途读取。
- 保留期清理任务是独立的定时作业，删除过期明细但不删汇总错误的边界需在计量数据模型票中定稿。
