# 部署：Kubernetes + Helm 单 chart，Higress Gateway API 做入口，SOPS+age 管密钥，GHCR 同 SHA 晋升与 gateway-canary 按 Project 灰度

0→1 部署基线：Kubernetes + Helm 单 chart（`deploy/helm/sass-platform/`，五个 Deployment `gateway`/`console-api`/`usage`/`ops-api`/`web` + `migrate` Job），三环境（local Compose / staging namespace / prod namespace）完全隔离；入口层用 **Higress** 的 **Gateway API**（`Gateway` + `HTTPRoute`）：公网 Gateway 只暴露 `api.<domain>` → `gateway` 与 `console.<domain>` → `web`，内网 Gateway 只暴露 `ops.<domain>` → `web`（`ops-api`/`console-api`/`usage` 无入口）；密钥用 **SOPS + age** 加密入 repo，CI 解密后 `helm upgrade` 写 K8s Secret；发布为 GitHub Actions 构建 GHCR 镜像（短 SHA 不可变 tag）→ 自动 staging → 手动批准同 SHA 晋升 prod；按 Project 灰度载体为 `gateway-canary` Deployment + Redis Set `canary:projects`（稳定网关鉴权后按 Project 转发原始请求，`X-Canary-Hop` 防环），v1 不做自动渐进式发布控制器。

## Considered Options

- **纯 Docker Compose 单机 + Caddy/nginx**：最轻，但入口 ACL（/ops 公网拦截）、滚动更新、密钥注入都要手搓，扩展与 PDB 无从谈起。未采用。
- **nginx-ingress**：通用，但 SSE 需逐项 annotation 调优（buffering/timeout），且与已采用的 Gateway API 方向不一致。未采用（按用户指定用 Higress + Gateway API）。
- **Vault / 云 KMS + External Secrets Operator**：多一套基础设施；0→1 团队规模无合规要求，SOPS+age 足够且可审计。未采用（留作后续）。
- **集群内自建 PG/Redis 为默认**：省外部依赖但备份/恢复/升级自己担；托管实例优先、无托管时集群内单实例 + 每日 `pg_dump` + AOF 作为可接受回退。写进规格而非硬性二选一。
- **Argo Rollouts / 自动百分比灰度**：#10 明确按 Project 灰度、不做随机百分比；手工 `gateway-canary` + Helm 足够且可控。未采用。
- **`gateway` 用 StatefulSet + PVC 保留 spool**：计量绝对不丢更强，但 spool 路径只在 XADD 与直写 PG 同时失败时出现且告警；v1 用 emptyDir 并把 Pod 重启丢失边界写进 runbook。未采用（后续可改）。

## Consequences

- 部署单元为 `gateway`、`console-api`、`usage`、`ops-api`、`web` 五个 workload + `migrate` Job；`console-api`/`ops-api`/`usage` 无任何入口，所有公网访问经 `gateway` 或 `web`。
- 公网 Gateway 不配置 `ops.<domain>` 的 listener/route，`/ops` 与 `/ops/api` 公网天然不可达；内网 Gateway 的 Service 不分配公网 IP。
- `api.<domain>` HTTPRoute 路径白名单 + `timeouts.request: 35m` + **不配置 `retry`**（避免代理层重发 POST 造成重复计量）；SSE 由 Higress 原生流式透传。
- 密钥（PG DSN、Redis 密码、`X-Platform-Service-Token`、会话密钥、IM webhook、证书）全部经 SOPS 加密入 repo；轮换 = 改密文 + 重新部署；`X-Platform-Service-Token` 与 Router 团队约定新旧并存窗口。
- go-zero `DevServer` 显式 `EnablePprof: false`、`/metrics` 只在集群内 `:6060` 由 monitoring Prometheus 抓取；日志 stdout JSON 保留 30 天；OTel → Tempo 14 天（prod 10%、staging 100%）；Grafana/Alertmanager 配置即代码在 `deploy/monitoring/`，告警走值班 IM webhook。
- 迁移由 Helm pre-upgrade hook `migrate` Job 执行（advisory lock，向前兼容），初始模型目录种子由 `seed-catalog` 一次性子命令导入并写 `ops_audit_events`。
- 新环境需部署：Higress（含 Gateway API CRD）、cert-manager 或手动证书 Secret、monitoring namespace（Prometheus/Grafana/Alertmanager/Tempo/OTel Collector）、GHCR + GitHub Environment secrets（staging/prod）与 required reviewers。
- 本 ADR 覆盖各文档中「部署票（未建）」占位；具体云厂商/SKU/LB 注解/域名值与 IM webhook 地址由 `values-<env>.yaml` 与 SOPS secret 落地，不再单开票。
