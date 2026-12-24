# 计量与调用明细全部落 PostgreSQL，按时间分区且 append-only

`usage_events`、`call_records`、`usage_aggregates` 全部落 PostgreSQL；明细表按时间范围分区（`usage_events` 按 `event_time`、`call_records` 按 `recorded_at`，月度分区），append-only，过期分区直接 `DROP`。0→1 不引入 ClickHouse/数仓，观察阈值定为月请求 > 1 亿或汇总查询 P95 > 1s 时再评估。

## Considered Options

- **ClickHouse 存明细 + 关系库存汇总**：明细扫描与聚合更强，但首批客户量级下多一套存储的运维成本不成比例，且与 ADR-0001 的租户作用域仓储/事务语义分离。未采用。
- **全部 ClickHouse**：同上的运维问题，且汇总与元数据无法同事务。未采用。

## Consequences

- 明细查询必须走索引与时间分区裁剪；新增查询前先看 `EXPLAIN`。
- 迁移边界：明细可投影到分析库，PG 保留 30 天热明细——写进运行手册。
- 价格与成本在查询时按事件时间匹配 `ModelPrice` 计算（见 `docs/data/metering-model.md` §6），事件本身不落金额。
