# 部署验收检查单归档（IMP-19）

对应 `docs/operations/deployment.md` §9「部署验收检查单（首部署与每次生产晋升前）」。
本归档区分两类条目：

- **`[x]` 仓库可验证（repo-verified）**：已由仓库测试、清单不变量、配置或代码证据确认；任何人可在本地复现（见各条「证据」）。
- **`[ ]` 待人工（pending human）**：需要真实集群、域名/TLS、SOPS/age 私钥、GHCR 凭据、审批人或运维网络才能执行，**本仓库分支未执行、未伪造结果**；执行时在「执行记录」列填写日期/SHA/环境/操作人。

> 状态：IMP-19（2026-12-26，分支 `imp-19`）整理。待人工条目在首部署/生产晋升时逐项执行并填表；负载与演练结果另见
> `docs/operations/launch-drill-report.md`。本文不声称任何真实集群演练已执行。

## 1. 检查单状态

| # | 检查项（deployment.md §9） | 状态 | 证据 / 待人工原因 | 执行记录 |
|---|---|---|---|---|
| 1 | 三个环境域名解析与 TLS 证书就绪；HTTP → HTTPS 301。 | `[ ]` 待人工 | 需真实域名与集群 DNS。仓库侧：`deploy/helm/sass-platform/templates/gateway/gateway-api.yaml` 定义 `public-https-redirect` / `internal-https-redirect`（HTTP 80 → 301 HTTPS），`certificate.yaml` 定义 cert-manager Certificate；`deploy_test.go` 的 `TestGatewayAPIInvariants` 断言 301 重定向与监听的 hostname。实际 DNS 解析、证书签发/有效期需在集群用 `kubectl get certificate,secret` 与 `openssl s_client` 确认（runbook §3.2）。 | |
| 2 | 公网 Gateway 仅监听 `api.<domain>`、`console.<domain>`；`curl https://api.<domain>/ops` 与 `https://console.<domain>/ops` 返回 404；`ops.<domain>` 公网不可达。 | `[ ]` 待人工 | 需真实 Ingress/Gateway + 公网入口。仓库侧：`gateway-api.yaml` 公网 listener 只含 `api.<domain>` / `console.<domain>`，`ops.<domain>` 仅在内部 Gateway `sass-platform-internal-gw`；`TestGatewayAPIInvariants` 断言无公网 ops listener 与路径白名单。真实 `curl` 404 验证需人工（见 `launch-drill-report.md` §b/§c 之外的首部署步骤）。 | |
| 3 | `api.<domain>` 的 HTTPRoute 路径白名单验证：`/v1/chat/completions`、`/v1/embeddings`、`/v1/models`、`/v1/models/{id}` 可达，其余 404；未配置 `retry`。 | `[ ]` 待人工 | 需真实集群路由。仓库侧：`gateway-api.yaml` 的 `api` HTTPRoute 路径白名单仅上述 4 条，且显式无 `retry`（注释说明重试会重复计量/重复上游调用）；`TestGatewayAPIInvariants` 断言白名单集合与「未配置 retry」。真实 404/可达性需人工 `curl`。 | |
| 4 | SSE 长流经 Higress 不被代理层截断（`timeouts.request: 35m`），30min 总上限由网关触发。 | `[ ]` 待人工 | 需集群实流验证。仓库侧：`gateway-api.yaml` 设置 `timeouts.request: 35m`（覆盖网关 30min 流上限）；`TestGatewayAPIInvariants` 断言 35m 超时；网关侧流上限/截断由 Go 测试覆盖（`backend/gateway/internal/server` 流相关测试）。30min 真实长流演练留待人工（`launch-drill-report.md` §a `streaming-ttft.js`）。 | |
| 5 | 各服务 liveness/readiness 通过；`/readyz` 依赖不可达时返回非 200；`gateway` 优雅关闭 60s 窗口生效。 | `[ ]` 待人工（部分仓库已验证） | 仓库侧：四个 Go 服务均暴露 `/healthz` + `/readyz`；`backend/gateway/internal/server/shutdown_test.go`（`TestHTTP_GracefulShutdownDrainsAndInterruptsStream`）验证 SIGTERM 排空与流中断、`inference_test.go` 验证 `/readyz` 200/503；`usage/internal/server` 有 `/readyz` 测试；chart 为各 workload 配置 liveness/readiness probe 及 `terminationGracePeriodSeconds: 75`（覆盖 60s 排空窗口），`TestWorkloadRolloutAndResourceInvariants` 断言。集群内 Pod readiness 与 60s 真实窗口需人工确认。 | |
| 6 | `DevServer` `/metrics` 只在集群内 `:6060` 可达、pprof 关闭（staging/prod）；Prometheus 抓到所有服务指标。 | `[x]` 仓库验证 + 集群抓取待人工 | 仓库侧：`backend/*/etc/*.yaml` 中 `EnablePprof: false`；chart `values.yaml` `enablePprof: "false"`、`metricsPort: "6060"`，`_helpers.tpl` 注入 `PROM_METRICS_PORT`/`ENABLE_PPROF`（`TestWorkloadRolloutAndResourceInvariants` 断言 `PROM_METRICS_PORT=6060`）；`templates/networkpolicy.yaml` 仅允许 `monitoring` namespace 访问 `:6060`（`TestNetworkPolicyInvariants` 断言）；`deploy/monitoring/prometheus-scrape.yaml` 通过 `*-metrics:6060` Service 抓取所有服务；`TestHelmLintAndTemplate` / `TestWorkloadRolloutAndResourceInvariants` 断言指标端口。真实 Prometheus target 全部 UP 需人工在集群确认。 | |
| 7 | 日志采集到集中存储并保留 30 天；OTel trace 出现在 Tempo（staging 100%、prod 10%）。 | `[ ]` 待人工 | 需集群采集层（Loki/日志 DaemonSet）与 Tempo 实例。仓库侧：服务 stdout JSON 日志由 `logx` 输出（`obslog`），`values-staging.yaml` 100% trace 采样、`values-prod.yaml` 10%（`OTEL_SAMPLING_RATIO`），`deploy/monitoring/otel-collector.yaml`（OTLP gRPC :4317）与 `tempo.yaml`（保留 14 天）；日志集中存储 30 天由集群现有 DaemonSet 配置负责，不在本 chart 内。真实 trace 查询与保留期需人工。 | |
| 8 | Alertmanager 测试告警路由到值班 IM 群；每条规则带 `runbook_url`。 | `[x]` 仓库验证 + 测试告警送达待人工 | 仓库侧：`deploy/monitoring/prometheus-rules.yaml` 共 14 条告警规则，每条带 `runbook_url` 注解指向 `docs/operations/runbook.md` 对应小节（15 处 `runbook_url`，含 1 处注释）；`deploy/monitoring/alertmanager.yaml` 路由到值班 IM webhook（渠道地址来自 SOPS secret）；`TestSecretsAndMonitoringInvariants` 断言所有规则含 `runbook_url` 与 alertmanager 路由。真实测试告警送达 IM 群需人工（`launch-drill-report.md` 未含此项，首部署时验证）。 | |
| 9 | `migrate` Job 在升级前执行成功；`seed-catalog` 导入初始目录并写 `ops_audit_events`。 | `[x]` 仓库验证 + 集群执行待人工 | 仓库侧：`deploy/helm/sass-platform/templates/jobs.yaml` 中 `migrate` Job 带 `helm.sh/hook: pre-install,pre-upgrade`（weight `-10`），`seed-catalog` 带 `post-install,post-upgrade`（weight `10`）；`TestJobsAndCanaryInvariants` 断言 hook 类型/权重；`cmd/migrate` 的 `migrate`/`seed-catalog`/`partition` 子命令由 `cmd/migrate` 与 `internal/catalog` 测试覆盖（含 `ops_audit_events` 写入 `actor=system`）。真实集群 Job 成功执行需人工。 | |
| 10 | `opsctl ops-admin create` 在运维网络创建首个 ops 账号；`/ops` 经内网 Gateway 可访问；公网不可达。 | `[ ]` 待人工（工具仓库已验证） | 仓库侧：`cmd/opsctl` 的 `ops-admin create/list/disable/enable/reset-password` 与 `canary add/remove/list` 由 `cmd/opsctl/main_test.go`（T-OPS-11/T-AUD-14）覆盖；`gateway-api.yaml` 中 `ops.<domain>` 仅在内部 Gateway `sass-platform-internal-gw`；`TestGatewayAPIInvariants` 断言。在运维网络用真实凭据创建首个 ops 账号并验证内网可达/公网不可达需人工。 | |
| 11 | SOPS 解密与环境 secret 注入正确；镜像不含凭据；`X-Platform-Service-Token` 与 Router 联调通过。 | `[ ]` 待人工 | 需 `sops`/`age` 私钥、GHCR 与 Router 联调。仓库侧：`deploy/secrets/{staging,prod}.enc.yaml` 为**明文占位模板**（标注 `REPLACE_ME_*`，无真实密钥），`deploy/secrets/README.md` 定义 age 公钥配置与 `STAGING_AGE_KEY`/`PROD_AGE_KEY` GitHub Environment secrets；`secret-secrets.yaml` 由 Helm 注入；`TestSecretsAndMonitoringInvariants` 断言 secret 模板清单与镜像无凭据（`${ENV}` 占位）；`X-Platform-Service-Token` 双值轮换窗口见 `deploy/secrets/README.md` 与 runbook §3.3。真实加密、注入与 Router 联调需人工（另见 `launch-drill-report.md` §d）。 | |
| 12 | HPA/PDB/NetworkPolicy 生效；`gateway-canary` 灰度演练（加入一个 Project → 15–30 分钟观察 → 清空）。 | `[ ]` 待人工（清单仓库已验证） | 仓库侧：`templates/hpa.yaml`、`pdb.yaml`、`networkpolicy.yaml`、`gateway/canary.yaml`；`TestWorkloadRolloutAndResourceInvariants`、`TestNetworkPolicyInvariants`、`TestJobsAndCanaryInvariants` 断言 HPA/PDB/NetworkPolicy 与 `gateway-canary` 的 `CANARY_MODE=true`、`canary:projects` Redis Set 路由；`cmd/opsctl` canary 子命令由测试覆盖。真实 HPA 伸缩、PDB 驱逐、NetworkPolicy 生效与 15–30 分钟灰度观察演练需人工（见 `launch-drill-report.md` §b）。 | |
| 13 | 回滚演练：`helm rollback` 或重跑上一 SHA 的 deploy 成功。 | `[ ]` 待人工 | 需要真实 Helm release 与集群。仓库侧：`.github/workflows/release.yml` 支持 `workflow_dispatch`（`environment=prod` + `sha` 输入，同一 SHA 不重新构建），使「重跑上一 SHA」可行；`TestReleaseWorkflowInvariants` 断言 workflow 输入/晋升不重建。真实 `helm rollback` 与上一 SHA 重跑演练需人工（见 `launch-drill-report.md` §c）。 | |

## 2. 汇总

- `[x]` 仓库可验证（附集群侧确认）：3 项（#6 指标/pprof/NetworkPolicy；#8 告警规则 `runbook_url` 与 alertmanager 路由配置；#9 migrate/seed-catalog hook 与代码测试）——三项的**集群运行时表现**仍需在首部署时核对
- `[ ]` 待人工执行（含集群/域名/密钥/审批）：10 项
- 全项 `[x]` 是**首部署/每次生产晋升前**的人工验收动作；本归档如实记录仓库侧已具备的证据与尚未执行的人工演练，不将待人工项标为完成。

## 3. 人工执行时的记录约定

执行者在「执行记录」列填写：日期（YYYY-MM-DD）、环境（staging/prod）、镜像 SHA（short 7 位）、操作人、结果（pass/fail + 备注/日志链接）。
演练类条目（#12 灰度、#13 回滚、#11 轮换、#9 迁移、#4 长流）同时把时间线、参数与观测数值记入 `docs/operations/launch-drill-report.md` 的对应章节。
