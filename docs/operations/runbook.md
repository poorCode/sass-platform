# 跨服务故障定位与排查 Runbook（轮廓）

#12 的产出。每条告警对应本文件的小节；实现阶段补细节（命令、仪表盘链接）。

## 0. 定位入口

1. **开发者报障** → 用响应头 `x-request-id` 在控制台「调用记录」按 request id 搜索 → 详情（状态码、错误码、耗时、TTFT、token、`usage_note`、上游错误摘要）。
2. **日志检索**：按 `request_id`、`trace_id`、`org_id`、`project_id`、`error_code` 过滤（JSON 日志）。
3. **调用链**：按采样到的 `trace_id` 看网关 → Router 的 span 耗时分解（`auth` / `quota` / `router.forward` / `meter.enqueue`）。
4. **计量侧**：request_id → `UsageEvent`（同 id）；`call_records.metered` 与 `usage_note` 判断是否计量/是否估算。
5. **指标**：Grafana「数据面 / 计量 / 控制面 / 基础设施」四块仪表盘。

## 1. 场景表

| 场景 | 告警信号 | 确认步骤 | 缓解动作 | 升级路径 |
|---|---|---|---|---|
| Router 全挂 / 熔断全开 | 5xx 率 / 路由熔断；503 `service_unavailable` 激增 | 看 Router 健康探测与各实例熔断状态；查 `router.forward` 错误分类 | 确认 Router 侧状态；临时扩容/摘除坏实例；恢复后确认熔断器关闭 | Router 团队 on-call |
| 上游超时 | TTFT P95 / 504 `upstream_timeout` 上升 | 看 `router.forward` 耗时分布；确认是 Router 还是推理后端慢 | 联系 Router；必要时按 Project 灰度关掉问题模型（`/ops/models/[id]` 置 `disabled`） | Router 团队 |
| 鉴权 Redis 不可用 | Redis 不可用告警；鉴权 Redis 回源次数激增 | 看 PKG 回源 QPS 与 PG 负载；鉴权失败是否上升 | Redis 恢复（fail-closed：回源 PG，若 PG 也挂则 503）；确认无凭据泄漏日志 | 基础设施 on-call |
| 限流 Redis 不可用 | 同 Redis 不可用；限流 fail-open 指标 | 确认限流中间件走 fail-open（放行）并告警已触发 | 恢复 Redis；恢复后看月度额度对账任务是否修正计数 | 基础设施 on-call |
| PG 不可用 | PG 可用性告警；目录/配额/调用记录查询失败 | 看连接池、慢查询、主从状态 | 恢复 PG；网关用缓存快照继续（目录/配额 30s 刷新失败沿用上次缓存） | 基础设施 on-call |
| 计量消费者积压 | lag > 10min | 看 `usage` 消费者实例是否存活、PG 写入是否慢、pending 数 | 重启/扩容 `usage`；确认 `XAUTOCLAIM` 回收正常 | 平台 on-call |
| 死信 stream 非空 | 死信 > 0 | 取死信载荷，按 `request_id` 对照；看 `usage_note`/错误 | 修复原因后从死信重放（按 `request_id` 幂等） | 平台 on-call |
| `XADD` 失败 / spool 文件增长 | `XADD` 失败 > 0；spool > 0 | 看 Redis 连接与 spool 目录；确认直写 PG 路径 | 恢复 Redis；spool 重放任务确认消费完并清理 | 平台 on-call |
| 磁盘满 | 磁盘指标 | 看日志、spool、PG 分区占用 | 清理过期日志/分区；处理 spool | 基础设施 on-call |
| 证书过期 | 外部探测/TLS 错误 | 看证书有效期 | 续期并重新加载 | 基础设施 on-call |
| 模型目录与 Router 漂移 | 每日探测不一致告警 | 看探测结果：Router 是否有该模型、是否拒调用 | 改目录（`/ops` 置 disabled）或修 Router；查最近目录变更 | 平台 + Router |
| 配额对账差异 | 每日对账差异 > 0.1% | 看差异 Project 的 UsageEvent 与 Redis `quota:month` 计数 | 以 UsageEvent 为准修正 Redis；查是否发生 Redis fail-open 窗口 | 平台 on-call |
| 发布回滚 | 灰度期错误率/延迟异常 | 看 `v1-canary` 指标对比 | 镜像回退（无状态）；`canary_projects` 清空；确认旧版本接回 | 平台 on-call |

## 2. 通用原则

- 先确认影响面（是否全局、是否特定 model/Project），再动手。
- 任何「放行」类降级（限流 fail-open、目录缓存沿用）恢复后都要**对账**（月度额度、当日汇总重建）。
- 找不到 request_id 时确认是否请求在鉴权前就被拒（`x-request-id` 在鉴权前生成，应仍可查 CallRecord；若未落库则查日志）。
- 每条告警附本文件对应小节链接（Alertmanager annotations）。
