# 计量事件经 Redis Streams 传输到 `usage` 消费者，PG 为事实源

网关请求结束时把 `UsageEvent` + `CallRecord` 一条事件 `XADD` 到 Redis Stream `metering:events`；`usage` 部署单元以 consumer group `XREADGROUP` 批量拉取，单事务写 PG（`ON CONFLICT (request_id) DO NOTHING`）并仅对插入成功的事件增量汇总，然后 `XACK`；`XAUTOCLAIM` 回收 pending，超重试上限进死信 stream + 告警。`XADD` 失败时降级直接写 PG（短重试）；PG 也失败则写本地磁盘 spool + 告警，由补偿任务重放。计量永不让请求失败。

## Considered Options

- **网关进程内有界队列直接批量写 PG**：少一个组件，但进程崩溃会丢失内存中待写事件，且把 PG 写入压力放到网关。未采用。
- **Kafka**：运维成本与 0→1 规模不匹配，且 Redis 已在网关热路径。未采用。

## Consequences

- Redis Streams 只作传输层，**落库后的 PG 才是事实源**；Redis 数据丢失由 spool/告警兜底，不依赖 Redis 持久化。
- 消费者必须幂等（`request_id` 唯一，见 #5）；阻塞读需把 in-flight 重试上限与死信纳入监控。
- go-zero 只提供低层 `XADD/XREADGROUP/XACK`，consumer group 管理、`XAUTOCLAIM`、死信、spool 重放均需自建。