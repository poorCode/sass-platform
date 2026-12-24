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
| `XADD` 失败 / spool 文件增长 | `XADD` 失败 > 0；spool > 0 | 看 Redis 连接与 spool 目录；确认直写 PG 路径；**注意**：gateway 的 spool 在 Pod `emptyDir` 上，Pod 重启会丢弃未重放文件（#18），先确认 Pod 是否被重启/驱逐并对照日志与 PG 计数 | 恢复 Redis；spool 重放任务确认消费完并清理；被重启丢弃的按 `request_id` 从日志补齐或标记差异 | 平台 on-call |
| 磁盘满 | 磁盘指标 | 看日志、spool、PG 分区占用 | 清理过期日志/分区；处理 spool | 基础设施 on-call |
| 证书过期 | 外部探测/TLS 错误 | 看证书有效期（Higress Gateway 引用的证书 Secret） | cert-manager 自动续期；手动证书在到期前 30 天更新 Secret 并触发 Gateway 重新加载（`docs/operations/deployment.md` §3.3） | 基础设施 on-call |
| 模型目录与 Router 漂移 | 每日探测不一致告警 | 看探测结果：Router 是否有该模型、是否拒调用 | 改目录（`/ops` 置 disabled）或修 Router；查最近目录变更 | 平台 + Router |
| 配额对账差异 | 每日对账差异 > 0.1% | 看差异 Project 的 UsageEvent 与 Redis `quota:month` 计数 | 以 UsageEvent 为准修正 Redis；查是否发生 Redis fail-open 窗口 | 平台 on-call |
| 发布回滚 | 灰度期错误率/延迟异常 | 看 `gateway-canary` 与稳定 gateway 指标对比 | 清空 Redis Set `canary:projects`（`opsctl canary remove` 或 `DEL`）+ 回退 `gateway-canary` 镜像；或 `helm rollback` / 重跑上一 SHA 的 deploy（`docs/operations/deployment.md` §6）；确认旧版本接回 | 平台 on-call |
| 迁移失败 / 发布卡在 migrate | Helm pre-upgrade hook `migrate` Job 失败/超时 | `kubectl -n <ns> logs job/migrate`；看 advisory lock 与失败语句 | Helm 升级中止（镜像与 DB 未继续变更）；已应用的语句需人工确认后修复并重新发布；向前兼容窗口内回滚镜像 | 平台 on-call |
| 审计分区缺失 / 写入失败 | 审计写入报错、5xx 上升 | 检查下月分区是否存在（`audit_events` / `ops_audit_events` 月度分区）；看分区管理任务日志 | 手工创建缺失分区（分区管理迁移/脚本）；确认业务回滚未产生不一致；补跑清理/建分区任务 | 平台 on-call |
| 数据主体删除请求 | 邮件/工单收到删除请求（手工流程，非告警） | 确认请求者身份与范围；在 `/ops` 停用用户并从 Org 移除/退出（#8 生命周期）；用户软删 30 天后硬删 | 写 `ops_audit_events`（`action=privacy.deletion_request`，仅 `user_id`/`status`）；计量与审计事实数据按保留期保留（`docs/operations/audit-and-privacy.md` §6）；回复业务/法务 | 平台 on-call + 业务/法务 |
| 密钥轮换 | — | 确认新旧密钥过渡期（`X-Platform-Service-Token` 与 Router 双值并存；PG/Redis 密码） | 更新 `deploy/secrets/<env>.enc.yaml` → PR 合并 → 重新部署滚动重启（`docs/operations/deployment.md` §3.3） | 平台 on-call |

## 2. 通用原则

- 先确认影响面（是否全局、是否特定 model/Project），再动手。
- 任何「放行」类降级（限流 fail-open、目录缓存沿用）恢复后都要**对账**（月度额度、当日汇总重建）。
- 找不到 request_id 时确认是否请求在鉴权前就被拒（`x-request-id` 在鉴权前生成，应仍可查 CallRecord；若未落库则查日志）。
- 每条告警附本文件对应小节链接（Alertmanager annotations）。
