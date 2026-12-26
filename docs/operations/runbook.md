# 跨服务故障定位与排查 Runbook

#12 的产出；IMP-19 补齐命令细节（§3）。每条告警对应本文件的小节（§1 场景表 / §3 命令细节 / §4 告警锚点）。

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

## 3. 命令细节

以下命令以 Helm release 名 `sass-platform`、命名空间 `<ns>`（如 `sass-platform-staging` / `sass-platform-prod`）、
镜像仓库与 GitHub Environment `staging` / `prod` 为约定。演练记录见 `docs/operations/launch-drill-report.md`。
`opsctl` 与 `migrate` 的全局 `-dsn` / `-redis` 标志取自 `backend/cmd/opsctl` 与 `backend/cmd/migrate` 的用法说明
（DSN 默认 `DATABASE_URL`）。四个 Go 镜像均内置 `psql`（`backend/Dockerfile`），`usage` 与 `console-api`
镜像均内置 `/app/migrate`（`migrate` / `seed-catalog` / `partition`）。

> 数据库角色：应用运行时使用最小权限的应用角色（`sass_app` 成员，计量/审计表仅 `SELECT, INSERT`），
> 没有分区 `DROP`/`CREATE` 权限；分区维护（`migrate partition`）与迁移需要 DDL 权限的迁移/owner 角色。
> `usage` 每日保留任务遇到权限不足（SQLSTATE 42501）时跳过分区 DROP 并继续行级清理，记录
> `partition_drop_skipped`（`SignalRetention`），不会中断当日任务；过期分区由迁移角色执行
> `migrate partition` 删除（Helm pre-upgrade 的 `migrate` Job 或上文的手工命令）。

### 3.1 发布回滚 / canary 清空

```sh
# 1) 查看发布历史，确定上一可用 revision 与镜像 SHA
helm history sass-platform -n <ns>
kubectl -n <ns> get deploy gateway gateway-canary console-api ops-api usage -o jsonpath='{range .items[*]}{.metadata.name}{"\t"}{.spec.template.spec.containers[0].image}{"\n"}{end}'

# 2) 清空灰度：从 Redis Set canary:projects 移除该 Project（或整集清空）
#    密码从 REDIS_PASSWORD 环境变量读取（不接受命令行参数）
REDIS_PASSWORD="$REDIS_PASSWORD" opsctl canary list -dsn "$DATABASE_URL" -redis "$REDIS_ADDR"
REDIS_PASSWORD="$REDIS_PASSWORD" opsctl canary remove <project_id> -dsn "$DATABASE_URL" -redis "$REDIS_ADDR"
# 兜底（opsctl 不可达时）：REDISCLI_AUTH="$REDIS_PASSWORD" redis-cli -h "$REDIS_ADDR" DEL canary:projects

# 3) 回退 gateway-canary（灰度镜像异常时）
kubectl -n <ns> rollout undo deploy/gateway-canary

# 4) 整体回滚到上一 revision（Helm 会重新执行 pre-upgrade 的 migrate hook，见 §3.5）
helm rollback sass-platform <revision> -n <ns>
kubectl -n <ns> rollout status deploy/gateway
kubectl -n <ns> rollout status deploy/gateway-canary

# 5) 或重跑上一 SHA 的 deploy（不重新构建，同一 SHA 晋升/回退）
gh workflow run release.yml -f environment=prod -f sha=<prev_sha>
gh run watch
```

回滚后确认 `/readyz` 返回 200、5xx 率与 p95 回落，并核对 `call_records` / `usage_events` 在切换窗口内无异常缺口（`docs/operations/deployment.md` §6）。

### 3.2 证书续期

```sh
# 1) 查看 Gateway 引用的证书 Secret 与有效期
kubectl -n <ns> get certificate,secret -l app.kubernetes.io/part-of=sass-platform
kubectl -n <ns> describe certificate <cert-name>

# 2) cert-manager 自动续期失败时手动触发续期
cmctl renew <cert-name> -n <ns>
cmctl status certificate <cert-name> -n <ns>

# 3) 手动证书（无 cert-manager）：更新 deploy/secrets/<env>.enc.yaml 中的 TLS 条目
sops --encrypt --in-place deploy/secrets/<env>.enc.yaml   # 编辑后重新加密，或 sops deploy/secrets/<env>.enc.yaml 直接编辑
git checkout -b chore/tls-renewal && git add deploy/secrets/<env>.enc.yaml && git commit -m "chore(deploy): renew TLS certificate"
# 开 PR → 合并后 staging 自动部署；prod 用 workflow_dispatch（environment=prod）晋升

# 4) 触发 Higress Gateway 重新加载证书（Secret 更新后）
kubectl -n <ns> rollout restart deploy/sass-platform-gw
kubectl -n <ns> rollout status deploy/sass-platform-gw

# 5) 验证新证书（本地与公网各验一次）
openssl s_client -connect api.<domain>:443 -servername api.<domain> < /dev/null 2>/dev/null | openssl x509 -noout -subject -dates
```

手动证书需在到期前 30 天更新（`docs/operations/deployment.md` §3.3、§2.2）。

### 3.3 密钥轮换

密钥（`X-Platform-Service-Token`、PG/Redis 密码、API 签名相关 secret）统一存于 `deploy/secrets/<env>.enc.yaml`（SOPS + age；模板清单见 `deploy/secrets/README.md`）。

```sh
# 1) 编辑并重新加密（sops 会按 .sops.yaml 选择 age 公钥；不要提交明文）
sops deploy/secrets/<env>.enc.yaml
# 或对新文件：sops --encrypt --in-place deploy/secrets/<env>.enc.yaml
git diff --stat deploy/secrets/<env>.enc.yaml

# 2) 提交 PR → 合并 → staging 自动部署；prod 走 workflow_dispatch（environment=prod，需要审批）
gh workflow run release.yml -f environment=prod -f sha=<merged_sha>

# 3) 观察滚动重启与就绪
kubectl -n <ns> rollout status deploy/gateway
kubectl -n <ns> rollout status deploy/console-api
curl -fsS https://api.<domain>/readyz

# 4) 核对 Secret 已注入新值（仅看 key，不打印值）
kubectl -n <ns> get secret sass-platform-secrets -o jsonpath='{.data}' | tr ',' '\n' | cut -d: -f1
```

**`X-Platform-Service-Token` 双值并存窗口**（`docs/operations/deployment.md` §3.3）：
1. 与 Router 团队约定切换窗口；Router 侧同时接受**旧值和新值**（双头/双值配置）。
2. 平台侧先在 `deploy/secrets/<env>.enc.yaml` 写入新值并部署（gateway 的 `gateway` 配置环境 `X_PLATFORM_SERVICE_TOKEN` 取新值）。
3. 观察 24 小时（网关 401/403 与 Router 5xx 无异常）后，通知 Router 团队移除旧值。
4. 若窗口内出现鉴权失败，先回滚平台值到旧值（重跑上一 SHA 或恢复 SOPS 提交），再排查。

PG/Redis 密码轮换同样走「新值可被双方接受 → 切换 → 旧值下线」：先在数据库/Redis 保留旧密码有效，再滚动重启消费方（`kubectl -n <ns> rollout restart deploy/<svc>`），确认连接恢复后废弃旧密码。

### 3.4 spool Pod 重启边界（`XADD` 失败 / spool 文件增长）

gateway 的计量 spool 位于 **per-pod `emptyDir`**（`METERING_SPOOL_DIR`；`docs/operations/deployment.md` §5、§11 / ADR-0011）。
**边界**：Pod 被重启/驱逐/滚动更新时，`emptyDir` 中尚未重放的 spool 文件会被丢弃；该路径仅在 `XADD` 与直写 PG 同时失败时触发并同步告警（风险在 v1 接受；后续改 StatefulSet + PVC）。

```sh
# 1) 确认 Pod 是否重启/驱逐（RESTARTS、AGE、node 与上一次退出原因）
kubectl -n <ns> get pods -l app.kubernetes.io/name=gateway -o wide
kubectl -n <ns> describe pod <gateway-pod> | sed -n '/Events:/,$p'

# 2) 查看 spool 相关日志与目录残留（当前 Pod 的 emptyDir）
kubectl -n <ns> logs deploy/gateway | grep -i spool
kubectl -n <ns> exec deploy/gateway -- sh -c 'ls -la "$METERING_SPOOL_DIR"'

# 3) 对账：以 call_records / usage_events 与日志按 request_id 补齐
#    （只补缺失的 request_id；不要重复计数，UsageEvent 按 request_id 幂等）
```

处理原则：先确认 Pod 重启原因（发布滚动、OOM、节点驱逐、HPA 缩容）；丢失窗口内按 `request_id` 从日志与 `call_records` 补齐或标记差异；记录到发布/演练报告。

### 3.5 迁移失败（Helm pre-upgrade hook `migrate`）

`migrate` Job 带 `helm.sh/hook: pre-upgrade`（见 `deploy/helm/sass-platform/templates/jobs.yaml`），在 helm 升级前执行；失败则 Helm 中止升级。迁移本身受 advisory lock 串行化且每条迁移幂等（`backend/cmd/migrate`）。

```sh
# 1) 查看失败 Job 的日志与状态（Hook 失败后 Job 可能被保留/清理，按 Helm 配置排查）
kubectl -n <ns> get job -l app.kubernetes.io/component=migrate
kubectl -n <ns> logs job/migrate
kubectl -n <ns> logs job/migrate --previous
kubectl -n <ns> get job migrate -o yaml

# 2) 确认 advisory lock 未被卡住（锁持有者会话）
kubectl -n <ns> exec deploy/console-api -- psql "$DATABASE_URL" -c \
  "SELECT locktype, objid, pid, granted FROM pg_locks WHERE locktype = 'advisory';"
# 若需释放僵死会话：在 PG 主机 SELECT pg_terminate_backend(<pid>);（先确认非在跑的 migrate）

# 3) 查看已应用的迁移记录
kubectl -n <ns> exec deploy/console-api -- psql "$DATABASE_URL" -c "SELECT * FROM schema_migrations ORDER BY 1;"
```

**处理顺序**：
- **不要回滚数据库**：已应用的 DDL 前向保留。Helm 升级已中止，镜像与 DB 未继续变更；修复失败语句并以新迁移向前修复（新增 `NNNNNN_*.up.sql`，重新构建发布）。
- 若需要回到旧镜像：在向前兼容窗口内执行 `helm rollback sass-platform <prev_revision> -n <ns>`（旧代码兼容新 schema 的窗口；破坏性变更需先与开发确认）。
- 手动重跑迁移（本地/排障）：`go run ./cmd/migrate migrate -dsn "$DATABASE_URL"`；
  初始目录种子：`go run ./cmd/migrate seed-catalog -f ../configs/models.yaml -dsn "$DATABASE_URL"`；
  分区维护：`go run ./cmd/migrate partition -dsn "$DATABASE_URL"`。
- 集群内手动重跑 Job：`kubectl -n <ns> delete job migrate && helm upgrade --wait sass-platform deploy/helm/sass-platform -n <ns>`。

### 3.6 审计分区缺失 / 写入失败

`audit_events` 与 `ops_audit_events` 按月 RANGE 分区（`backend/migrations/000006_audit.up.sql`）；分区管理任务由 `migrate partition` 提供（每月预建当月与下月，清理过期分区）。

```sh
# 1) 列出已有分区，确认当月/下月是否缺失
kubectl -n <ns> exec deploy/console-api -- psql "$DATABASE_URL" -c \
  "SELECT relname FROM pg_class WHERE relname LIKE 'audit_events_%' OR relname LIKE 'ops_audit_events_%' ORDER BY 1;"

# 2) 首选：重跑分区维护（幂等）。
#    注意：CREATE/DROP 分区需要 DDL 权限（迁移/owner 角色）。usage 镜像与
#    console-api 镜像都带 /app/migrate，但 Pod 的 DATABASE_URL 若是最小权限
#    应用角色（sass_app），DROP 会被跳过（usage 日志记录 partition_drop_skipped，
#    行级清理照常执行）；此时请使用具备 DDL 权限的 DSN（迁移角色）执行：
kubectl -n <ns> exec deploy/usage -- /app/migrate partition -dsn "$DATABASE_URL"
# 或：由迁移角色在集群内跑一次临时 Pod（console-api 镜像，command /app/migrate partition），
#     或本地/排障：go run ./cmd/migrate partition -dsn "<migration-role-dsn>"

# 3) 兜底：手工 SQL 创建缺失月份分区（以 2026-01 为例；对 audit_events 与 ops_audit_events 各执行一次）
#    CREATE TABLE IF NOT EXISTS audit_events_2026_01 PARTITION OF audit_events
#      FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
#    CREATE TABLE IF NOT EXISTS ops_audit_events_2026_01 PARTITION OF ops_audit_events
#      FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
#    GRANT SELECT, INSERT ON audit_events_2026_01, ops_audit_events_2026_01 TO sass_app;
```

分区补齐后确认审计写入恢复（无 5xx、无 `no partition of relation ... found` 错误），检查缺失窗口内是否有业务不一致，并补跑清理/建分区任务。

### 3.7 数据主体删除步骤（手工流程，v1 无自助）

依据 `docs/operations/audit-and-privacy.md` §6.2：v1 不做自助删除，由平台运维按本流程处理并记录。

```sh
# 1) 确认请求者身份与范围（用户 / Org / Project）；定位用户
#    控制台/ops 侧：GET /ops/api/users?email=<email>（见 ops-api）
opsctl ops-admin list                                   # 确认操作者账号
#    查用户行（user_id 形如 usr_...）
kubectl -n <ns> exec deploy/console-api -- psql "$DATABASE_URL" -c \
  "SELECT user_id, email, status FROM users WHERE email = '<email>';"

# 2) 停用用户（撤销会话与登录）并记录审计
#    /ops/users 控制台操作，或 POST /ops/api/users/:id/disable，或：
opsctl ops-admin disable <email|opu_id>                 # 仅当目标为 ops 账号
#    普通租户用户在控制台 /ops/users 停用（ops-api: post /users/:id/disable）

# 3) 从 Org 移除成员 / 退出（#8 生命周期）：控制台 /members 或运维接口
#    确认目标用户不再是任何 Org 的活跃成员，API Key 失效

# 4) 用户行软删（30 天后由保留任务硬删；见 usage/internal/retention）
#    通过控制台/ops 流程或直接 SQL（确认 schema 有 deleted_at 列后执行）：
#    UPDATE users SET deleted_at = now() WHERE user_id = 'usr_...';

# 5) 写处理记录（ops_audit_events，追加写，仅 user_id 与 status，不写邮箱等 PII）
#    action='privacy.deletion_request', actor=opu_..., before/after 仅 {"user_id":"usr_...","status":"..."}
```

**不删除的内容**：`UsageEvent`、`UsageAggregate`、`CallRecord` 与审计事件作为计量与安全审计事实数据按保留期保留（24 个月 / 90 天，`audit-and-privacy.md` §6.1），不随租户或数据主体删除而删除；回复业务/法务并在 `ops_audit_events` 留痕。

### 3.8 告警锚点

告警规则见 `deploy/monitoring/prometheus-rules.yaml`（每条带 `runbook_url` 指向本文件对应小节）；核对清单：

| 告警 | 场景（§1） | 命令（§3） |
|---|---|---|
| `GatewayHigh5xxRate` / `GatewayHighP95Latency` / `GatewayHighTTFTP95` | Router 全挂 / 上游超时 / 发布回滚 | §3.1 |
| `RouterCircuitBreakerOpen` | Router 全挂 / 熔断 | §1 |
| `GatewayRateLimitSpike` | 限流 Redis 不可用 / 限流行为 | §1 |
| `GatewayRateLimitFailOpen` | 限流 Redis 不可用（fail-open） | §1 |
| `MeteringConsumerLag` / `MeteringDeadLetterNonEmpty` | 计量消费者积压 / 死信 stream | §1 |
| `MeteringXADDFailures` / `MeteringSpoolFiles` | `XADD` 失败 / spool 文件增长 | §3.4 |
| `MeteringReconciliationDiff` | 配额对账差异 | §1 |
| `ConsoleLoginFailureSpike` | 控制面鉴权异常 | §1 |
| `DependencyUnavailable` | PG / Redis 不可用 | §1 |
| `WorkloadPodNotReady` / `HPAMaxReplicasReached` | 发布、扩容与 Pod 就绪 | §3.1、§3.5 |
