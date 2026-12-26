# 部署拓扑、环境划分、密钥与发布规格

#18「部署拓扑、环境划分、密钥与配置管理、发布/灰度载体」的产出。上游依赖：#2 领域模型、#10 数据面网关（部署单元、优雅关闭、发布与灰度）、#11 控制台 IA（`CONSOLE_API_URL`、`web/` 部署）、#12 可观测性（日志/指标/追踪落点）、#17 测试策略（`backend/docker-compose.test.yml`、负载脚本）、#19 最小内部运维页（`ops-api`、`OPS_API_URL`、`opsctl`）、ADR-0012/0018/0019/0020。

本文件收掉 #10、#11、#12、#19 中标为「部署票（未建）」的全部悬挂点，并关闭 #10 的「域名/TLS、负载均衡、环境划分、密钥管理、副本数与资源配额」。

## 1. 环境划分与隔离边界

| 环境 | 载体 | 依赖 | 域名 | 用途 |
|---|---|---|---|---|
| **local** | 混合本地：`backend/docker-compose.test.yml` 仅起 PG/Redis（`127.0.0.1:15432` / `:16379`），其余进程本机运行（`go run` 启动 `gateway`/`console-api`/`usage`/`ops-api`，`pnpm dev` 启动 `web`，`cmd/fakerouter` 作上游 Router）；无整套栈的 Compose 文件 | 容器本地 PG/Redis + 本机进程 | `localhost:<port>`（`web` 3000、gateway 8080、console-api 8081、ops-api 8082、usage 8083） | 开发、单测/集成/E2E、负载脚本 |
| **staging** | Kubernetes namespace `sass-platform-staging` + Helm | 独立 PG/Redis 实例（独立库/凭据） | `api.staging.<domain>`、`console.staging.<domain>`、`ops.staging.<domain>` | 预发验证、负载脚本（#17 §4）、prod 发布前必过 |
| **prod** | Kubernetes namespace `sass-platform` + Helm | 独立 PG/Redis 实例（独立库/凭据） | `api.<domain>`、`console.<domain>`、`ops.<domain>` | 生产 |

- 三环境之间**数据、密钥、Redis 完全隔离**，不共享任何 PG/Redis 实例、namespace、secret 或域名证书。
- `<domain>` 为占位符，具体值由 `deploy/helm/sass-platform/values-<env>.yaml` 填入。staging 与 prod 同构，仅域名前缀、副本数、资源与采样率不同。
- 发布顺序：`master` → 自动部署 staging → 验证通过后手动批准晋升 prod（§6）。
- 本地开发只用 `backend/docker-compose.test.yml` 起 PG/Redis；服务进程本机 `go run` / `pnpm dev` 启动（见 `backend/README.md` 与 `web/README.md`），E2E 则由 `web/scripts/e2e-backend.mjs` 构建并启动真实 `console-api`/`ops-api`。

## 2. 拓扑与入口

### 2.1 部署单元（五个 workload + 可选 Job）

| workload | 类型 | 暴露 | 职责 |
|---|---|---|---|
| `gateway` | Deployment | 经公网 Gateway `api.<domain>` 暴露 `/v1` | 数据面：鉴权、配额/限流、流式转发、计量 `XADD`（#10） |
| `console-api` | Deployment | 仅集群内 Service（由 `web` 反代 `/console/api`）；**无入口** | 控制面 API：会话、组织/项目/成员/Key、用量、调用记录、审计（#9） |
| `usage` | Deployment | 无入口 | 计量消费者（`XREADGROUP`）、清理/对账/重建定时任务（#5、ADR-0011） |
| `ops-api` | Deployment | 仅集群内 Service（由 `web` 反代 `/ops/api`）；**无入口** | 内部运维 API（#19、ADR-0020） |
| `web` | Deployment | 经公网 Gateway `console.<domain>` 与内网 Gateway `ops.<domain>` 暴露 | Next.js 16 控制台 + `(ops)` 路由组的 BFF 反代（ADR-0016） |
| `migrate` | Job（Helm pre-upgrade hook） | — | 数据库迁移（§7）；`seed-catalog` 一次性种子 |

- 所有 Go 服务与 `web` 均**无状态**（状态在 PG/Redis）；`usage` 的定时任务用 PostgreSQL advisory lock 或 Redis 分布式锁保证单实例执行（多副本安全）。
- 不引入服务网格；服务间只用 Kubernetes Service DNS 通信。

### 2.2 入口：Higress + Gateway API

入口层用 **Higress**（Gateway API conformant 实现，GatewayClass `higress-gateway`，controllerName `higress.io/gateway-controller`），不使用 nginx-ingress。所有路由以 `gateway.networking.k8s.io/v1` 的 `Gateway` 与 `HTTPRoute` 声明在 Helm chart 的 `templates/gateway/` 下。

**公网 Gateway**（`sass-platform-gw`，Service 类型 LoadBalancer / 平台公网 LB）：

| listener | Host | 指向 | HTTPRoute 规则 |
|---|---|---|---|
| HTTPS 443 | `api.<domain>` | `gateway` Service :8080 | 路径限定 `POST /v1/chat/completions`、`POST /v1/embeddings`、`GET /v1/models`、`GET /v1/models/{id}`；`timeouts.request: 35m`（覆盖网关 30min 单请求总上限）；**不配置 `retry`**（Higress 仅在被显式配置时才重试；避免代理层重发 POST 造成重复计量与重复调用）；不设请求体大小限制以外的改写（网关自身 `MaxBytesReader` 8MB → 413）；SSE 流式原生透传（Higress 完整流式处理、无响应缓冲） |
| HTTPS 443 | `console.<domain>` | `web` Service :3000 | 路径 `/` 前缀全部转发（Next.js 内部同源反代 `/console/api` → `console-api`） |
| HTTP 80 | 同上 | — | 301 重定向到 HTTPS |

**内网 Gateway**（`sass-platform-internal-gw`，Service 类型 LoadBalancer + 内部 LB 注解或 ClusterIP + 内网 VPN 入口，**不分配公网 IP**）：

| listener | Host | 指向 | HTTPRoute 规则 |
|---|---|---|---|
| HTTPS 443 | `ops.<domain>` | `web` Service :3000 | 路径 `/ops` 前缀（含 `/ops/api`、`/ops/login` 等），由 `web` 的 rewrite 把 `/ops/api/:path*` → `OPS_API_URL`（`ops-api` 集群内 Service） |

- **公网 Gateway 不配置 `ops.<domain>` 的 listener / HTTPRoute**：公网请求无匹配，Higress 返回 404，`/ops` 与 `/ops/api` 天然不暴露；`console-api`、`ops-api`、`usage` 均无 Ingress/Gateway 入口。
- `api.<domain>` 的 SSE 长连接由 Higress 流式处理；`timeouts.request` 设 35min 防止代理层早于网关 30min 上限切断长流；`timeouts.backendRequest` 不设（网关自身有阶梯超时）。网关侧的超时阶梯（连接 1s、非流式 300s、首字节 60s、帧间 120s、总 30min）不变，代理层只做上界兜底。
- 健康检查：每个 Go 服务主端口提供 `/healthz`（存活）与 `/readyz`（就绪：预热完成 + 依赖可达），`web` 提供 Next.js 默认健康路径（或 `/`）；K8s liveness/readiness probe 直接打 Pod 端口（不经 Gateway）。
- TLS：HTTPS listener 引用集群证书 Secret（`cert-manager` 可用则由其签发，否则证书放入 `deploy/secrets/` 并用 SOPS 加密后由 Helm 创建 Secret）；HTTP listener 仅 301 重定向。

## 3. 密钥与配置管理

### 3.1 工具：SOPS + age

- 加密文件按环境入 repo：`deploy/secrets/<env>.enc.yaml`（`secrets.yaml` 的 `encrypted_regex` 匹配所有值）；解密密钥（age 私钥）存 GitHub Environment `staging` / `prod` 的 secret 与运维人员的本地 key。
- CI 解密后 `helm upgrade` 写入 K8s Secret；非敏感配置放 `deploy/helm/sass-platform/values-<env>.yaml`（明文入 repo，可代码评审）。
- 应用侧 `etc/<service>.yaml` 用 `${ENV}` 占位（`conf.MustLoad(..., conf.UseEnv())`），容器 env 来自 K8s Secret + values；**镜像不包含任何凭据**。
- 本地开发用 `.env.local`（gitignore），不由 SOPS 管理。

### 3.2 配置与密钥清单

| 项 | 作用域 | 来源 | 备注 |
|---|---|---|---|
| `DATABASE_URL`（PG DSN） | 四 Go 服务 + `opsctl` + `migrate` | SOPS → K8s Secret | staging/prod 各一套独立实例；应用角色最小权限（`sass_app`），无分区 DDL 权限；分区维护/迁移用迁移角色执行 `migrate partition`（runbook §3.6） |
| `REDIS_ADDR` / `REDIS_PASSWORD` | 四 Go 服务 + `opsctl` | SOPS → Secret | 各环境独立实例 |
| `X-Platform-Service-Token` | `gateway` | SOPS → Secret | 网关→Router 内部凭据；与 Router 团队约定**新旧并存窗口**（双头/Router 侧同时接受新旧两个值）轮换 |
| `ROUTER_ENDPOINTS`（静态 endpoints） | `gateway` | values-<env>.yaml | 非敏感；变更走重新部署（ADR-0012） |
| `CANARY_GATEWAY_ENDPOINTS`（canary gateway 集群内地址） | `gateway` | values-<env>.yaml | 仅 gateway 灰度用（§6.2），非敏感 |
| `SESSION_SECRET` / CSRF 派生密钥（控制台） | `console-api` | SOPS → Secret | 会话令牌为不透明随机值，不依赖签名密钥；保留用于 HMAC/派生 |
| `OPS_SESSION_SECRET` / OPS CSRF 派生密钥 | `ops-api` | SOPS → Secret | 与租户控制台不同值，互不通用 |
| `SITE_ORIGIN` | `console-api`、`ops-api` | values-<env>.yaml | Origin/Referer 校验（CSRF 双校验）。会话 cookie 为 `__Host-` 前缀（仅主机名限定，不支持 `Domain`），不设 `COOKIE_DOMAIN` |
| `OTEL_EXPORTER_OTLP_ENDPOINT`、`OTEL_SAMPLING_RATIO` | 四 Go 服务 | values-<env>.yaml | prod 0.1、staging/local 1.0 |
| `PROM_METRICS_PORT=6060`、`DEV_SERVER_PPROF=false` | 四 Go 服务 | values-<env>.yaml | §4 |
| `CONSOLE_API_URL` | `web` | values-<env>.yaml | `web` 服务端 `rewrites` 目标（集群内 `http://console-api.<ns>.svc.cluster.local:8080`） |
| `OPS_API_URL` | `web` | values-<env>.yaml | `web` 的 `/ops/api` 反代目标（集群内 `http://ops-api.<ns>.svc.cluster.local:8080`） |
| `CANARY_PROJECTS`（Redis Set 名/初始名单） | `gateway` | values-<env>.yaml（初始为空） | 运行时由 `opsctl canary add|remove|list` 修改 Redis Set `canary:projects`；§6.2 |
| `SUPPORT_EMAIL` / `SUPPORT_LINK` | `web` | values-<env>.yaml | 控制台侧栏「需要帮助？」入口（`mailto:` 预填主题 / 支持链接；#12 §7.4，`web/src/lib/support.ts`） |
| `RETIRE_NOTICE_DAYS`（模型退役公告天数，默认 30） | `ops-api` | values-<env>.yaml | #19 |
| 告警路由 webhook（IM 群） | Alertmanager | SOPS → Secret | 默认企业微信/钉钉/飞书通用 webhook；可选邮件 |
| `PG`/`Redis` 备份位置与凭据 | 基础设施 | SOPS → Secret | §5 |
| 证书（TLS） | `cert-manager` 或 SOPS Secret | — | §2.2 |

### 3.3 轮换

- **常规密钥**（PG/Redis 密码、`SESSION_SECRET`、`OPS_SESSION_SECRET`）：更新 `deploy/secrets/<env>.enc.yaml` → PR 评审 → 合并后重新部署（滚动重启读取新 env）；PG/Redis 侧先改服务端支持新旧并存或安排维护窗口。
- **`X-Platform-Service-Token`**：与 Router 团队约定过渡期同时接受旧值与新值，平台先切到新值，观察稳定后 Router 停旧值。
- **证书**：`cert-manager` 自动续期；手动证书在到期前 30 天更新 Secret 并触发 Gateway 重新加载（runbook「证书过期」场景）。
- 每次轮换记录在 `ops_audit_events` 之外的发布记录（PR/变更单）；不在本文件定义额外轮换系统。

## 4. 可观测性落点

- **指标**：每个 Go 服务显式配置 go-zero `DevServer`：`Port: 6060`、`EnableMetrics: true`、`EnablePprof: false`（staging/prod；local 可开 pprof），并只暴露集群内 `*-metrics:6060`（NetworkPolicy 只允许 `monitoring` namespace 抓取）；主端口只暴露业务路由 + `/healthz` + `/readyz`。Prometheus（monitoring namespace）按 ServiceMonitor/静态配置抓取。
- **日志**：全服务 stdout JSON（`logx` `Encoding: json`），由集群现有日志采集 DaemonSet 收集，统一保留 **30 天**（不记录 body/SSE 帧/凭据，#12 §2）。审计在 PG 保留 24 个月、CallRecord 90 天、UsageEvent/UsageAggregate 24 个月，不受日志保留影响。
- **追踪**：集群内 OTel Collector（`otlpgrpc` 接收 4317）→ **Tempo**（`monitoring` namespace），保留 **14 天**；prod 采样 10%、staging/local 100%（`OTEL_SAMPLING_RATIO` 配置项，#12 §5、ADR-0017）。
- **告警**：Prometheus + Grafana + Alertmanager 以配置即代码放在 `deploy/monitoring/`（`prometheus-rules.yaml` 含 `runbook_url` 注解指向 `docs/operations/runbook.md` 对应小节、`alertmanager.yaml` 路由到值班 IM 群 webhook（默认通用 webhook，渠道地址来自 SOPS secret）、Grafana dashboard JSON），部署到 `monitoring` namespace。
- **pprof**：生产与预发关闭；local 可开。DevServer 的 `/metrics` 与 `/healthz` 仅集群内网可见，不经 Gateway 暴露。

## 5. 副本数、资源与伸缩（单区域、首批小客户）

| workload | staging 副本 | prod 副本 | prod HPA | requests → limits |
|---|---|---|---|---|
| `gateway` | 1 | 2（HPA 2–6，CPU 70%） | 有 | 200m / 256Mi → 1 / 1Gi |
| `console-api` | 1 | 2（HPA 2–4，CPU 70%） | 有 | 100m / 128Mi → 500m / 512Mi |
| `usage` | 1 | 1（consumer group 可多副本，v1 先 1，崩溃由 `XAUTOCLAIM` 回收） | 无（v1 手动） | 100m / 256Mi → 1 / 1Gi |
| `ops-api` | 1 | 1 | 无 | 50m / 64Mi → 200m / 256Mi |
| `web` | 1 | 2（HPA 2–4，CPU 70%） | 有 | 200m / 256Mi → 1 / 1Gi |

- **gateway 的磁盘 spool（ADR-0011 兜底）**：per-pod `emptyDir`（Deployment + HPA 保持简单）；风险已记录——Pod 重启会丢弃尚未重放的 spool 文件，但该路径只在 `XADD` 与直写 PG **同时失败**时出现且同步告警（runbook「XADD 失败 / spool 文件增长」场景）。若后续要求计量绝对不丢，再改为 StatefulSet + per-replica PVC（不在 v1）。
- **PostgreSQL / Redis 形态**：优先托管实例（云 RDS/Redis 或平台现有托管 PG/Redis），staging 与 prod 各一套独立实例；无托管时在集群内以单实例 StatefulSet 部署（PG 可选主备），配每日 `pg_dump` CronJob + Redis AOF；不引入 ClickHouse/Kafka。
- 容量假设（#2、#5）：单区域、首批小客户、真实业务最小生产级；观察阈值（月请求 > 1 亿或汇总查询 P95 > 1s 再评估分析型存储）写进运行手册，不自动伸缩存储。
- **PodDisruptionBudget**：`gateway`/`console-api`/`web` prod `minAvailable: 1`；`usage`/`ops-api` 单副本不设 PDB（接受短暂不可用，`usage` 由 Redis Streams 缓冲）。
- **滚动策略**：`maxUnavailable: 25%`、`maxSurge: 25%`（与 #10 §9 的 25% 一致）；readiness 通过后再摘旧实例；`terminationGracePeriodSeconds: 75`（> 网关 60s 优雅关闭窗口，#10 §8）。
- **NetworkPolicy**：`gateway` 只允许来自公网 Gateway 与到 PG/Redis/Router/monitoring；`console-api`/`ops-api` 只允许来自 `web` 与到 PG/Redis/OTel/monitoring；`usage` 只允许到 PG/Redis/OTel/monitoring；`ops-api` 额外只允许来自 `web`（内网 Gateway 的 `/ops` 流量经 `web`）；`gateway-canary`（`canary.enabled=true` 时）仅允许来自稳定 `gateway` Pod 的入站与同 `gateway` 的出站。staging/prod 的 `networkPolicy.egress.allowedCIDRs` 收窄为私网网段占位（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`），首部署前替换为该环境实际 PG/Redis/Router CIDR。

## 6. 发布流水线、镜像与版本

### 6.1 镜像、标签与流水线

- GitHub Actions 新增 `release` workflow：仅在 `master` 上 CI（`backend` + `web`，见 #17）通过后触发。
- 构建并推送 5 个镜像到 GHCR：`ghcr.io/poorcode/sass-platform/{gateway,console-api,usage,ops-api,web}`；镜像 tag = **git 短 SHA（不可变）**，另追 `staging`/`latest` 便利标签（部署只引用短 SHA）。
- 自动部署 **staging**（`helm upgrade --install sass-platform deploy/helm/sass-platform -n sass-platform-staging -f values-staging.yaml --set image.tag=<sha>`，kubeconfig 存 GitHub Environment `staging` 的 secret）。
- **生产部署**：`workflow_dispatch`（输入 SHA，默认 `master` 当前）→ GitHub Environment `prod` 的 **required reviewers 批准** → 同一 SHA 晋升，**不重新构建**；回滚 = 重跑上一 SHA 的 deploy 或 `helm rollback`。
- 版本策略：monorepo 同 commit 构建、同 SHA 发布为一组；`console-api` + `web` 同版本发布（ADR-0015）；`usage`/`ops-api` 随组发布；`gateway` 可按 §6.2 单独把上一 SHA 留在 prod（灰度）。`migrate` Job 使用同 SHA 的迁移镜像。

### 6.2 `canary_projects` 载体与按 Project 灰度（#10 §9 定稿）

- 载体 (a)：**gateway 镜像的按 Project 灰度**。
  - 在目标 namespace 另起 `gateway-canary` Deployment（新镜像 + 相同配置，唯一区别是镜像 tag 与 `CANARY_MODE=true`）+ 内部 Service `gateway-canary`。
  - 稳定 `gateway` 的配置项 `canary_gateway_endpoints` 指向 `gateway-canary` 集群内地址；灰度名单是 Redis Set `canary:projects`（成员为 `project_id`；运行时生效，`opsctl canary add <project_id>` / `remove` / `list` 维护，value 存于 `CANARY_PROJECTS`/Redis）。
  - 数据流：稳定 `gateway` 完成鉴权并识别 Project 后，若 `SISMEMBER canary:projects <project_id>` 为真，把**原始请求**转发给 `gateway-canary`（附 `X-Canary-Hop: 1` 防环；`gateway-canary` 侧检测到该头则**不再二次转发**，完整执行一遍管线）；`gateway-canary` 直接返回响应给客户端（或经稳定网关透传）。
  - 观察 15–30 分钟关键指标（错误率、P95、TTFT、上游错误、计量积压）后，把 canary 镜像滚动晋升为稳定：更新主 `gateway` Deployment 镜像为同一 SHA，删除 `gateway-canary` 与清空 `canary:projects`。
  - 回滚：清空 `canary:projects`（或 `opsctl canary remove` 全量）+ `gateway-canary` 镜像回退；稳定 `gateway` 不受影响。
  - 做按流量百分比随机灰度与上游 Router endpoints 的按 Project 灰度（`v1-canary` 的 Router 端点语义）v1 不做。
- 观察窗口与指标沿用 #10 §9、#12 告警阈值与 runbook「发布回滚」场景。

### 6.3 其他发布约定

- 不引入 Canary/Argo Rollouts 等自动渐进式发布控制器（v1 用 Helm + `gateway-canary` 手工灰度）；不做自动蓝绿。
- 发布前在 staging 跑负载脚本（#17 §4），结果记入发布检查单。
- 数据库迁移向前兼容（先加列/表再用，旧列下个版本再删）；镜像回退不依赖迁移回退（迁移是向前的，回退只在兼容窗口内）。

## 7. 数据库迁移与初始目录种子

- 迁移文件放 `backend/migrations/`（编号 SQL）；工具 `golang-migrate`，做进 Helm pre-upgrade hook 的 `migrate` Job（单次执行 + PostgreSQL advisory lock 防并发；先于新 Pod 滚动）。
- 只允许向前兼容的迁移（先加列/表、旧列下个版本再删）；破坏性迁移等旧版本完全下线后单独执行（独立 Job/手工，不进常规发布）。迁移失败则 Helm 升级中止并回滚（镜像与 DB 都不动——失败前已应用的语句需人工确认后再处理，runbook 记）。
- **初始模型目录种子**：`configs/models.yaml` 由 `migrate` 镜像内的 `seed-catalog` 一次性子命令（Helm hook Job 或手工 `kubectl exec`）导入，写 `ops_audit_events`（actor=`system`）；不进 `/ops`（#19 已定 `opsctl` 不做播种）。
- 本地：`make migrate` 对 Compose 栈执行同一迁移文件；测试：migration 每套件跑一次（#17 §2.2）。

## 8. 明确不做（本期）

- 多区域/多活与多集群；服务网格；Vault/外部 KMS（SOPS + age 足够 0→1）；CDN/WAF（如需由现有入口层挂）；自动蓝绿/自动渐进式发布控制器；按流量百分比随机灰度；支付/结算；超出 #19 规格的内部后台。

## 9. 部署验收检查单（首部署与每次生产晋升前）

- [ ] 三个环境域名解析与 TLS 证书就绪；HTTP → HTTPS 301。
- [ ] 公网 Gateway 仅监听 `api.<domain>`、`console.<domain>`；`curl https://api.<domain>/ops` 与 `https://console.<domain>/ops` 返回 404；`ops.<domain>` 公网不可达。
- [ ] `api.<domain>` 的 HTTPRoute 路径白名单验证：`/v1/chat/completions`、`/v1/embeddings`、`/v1/models`、`/v1/models/{id}` 可达，其余 404；未配置 `retry`。
- [ ] SSE 长流经 Higress 不被代理层截断（`timeouts.request: 35m`），30min 总上限由网关触发。
- [ ] 各服务 liveness/readiness 通过；`/readyz` 依赖不可达时返回非 200；`gateway` 优雅关闭 60s 窗口生效。
- [ ] `DevServer` `/metrics` 只在集群内 `:6060` 可达、pprof 关闭（staging/prod）；Prometheus 抓到所有服务指标。
- [ ] 日志采集到集中存储并保留 30 天；OTel trace 出现在 Tempo（staging 100%、prod 10%）。
- [ ] Alertmanager 测试告警路由到值班 IM 群；每条规则带 `runbook_url`。
- [ ] `migrate` Job 在升级前执行成功；`seed-catalog` 导入初始目录并写 `ops_audit_events`。
- [ ] `opsctl ops-admin create` 在运维网络创建首个 ops 账号；`/ops` 经内网 Gateway 可访问；公网不可达。
- [ ] SOPS 解密与环境 secret 注入正确；镜像不含凭据；`X-Platform-Service-Token` 与 Router 联调通过。
- [ ] HPA/PDB/NetworkPolicy 生效；`gateway-canary` 灰度演练（加入一个 Project → 15–30 分钟观察 → 清空）。
- [ ] 回滚演练：`helm rollback` 或重跑上一 SHA 的 deploy 成功。

> 状态归档（仓库可验证 `[x]` 证据 vs 待人工 `[ ]` 项）见 `docs/operations/deployment-checklist-archive.md`（IMP-19）；
> 负载与演练记录模板见 `docs/operations/launch-drill-report.md`。

## 10. 与其它文档的同步

- `docs/architecture/data-plane-gateway.md` §13 悬挂点：部署票项标记已由本文件关闭；§8 部署单元四个 + 入口引用本文件；§9 灰度载体引用 §6.2。
- `docs/operations/observability.md` §8 悬挂点：`/metrics` 端口/pprof 关闭/日志采集/告警渠道已定（本文件 §4）。
- `docs/architecture/console-ia.md` §11 悬挂点：`CONSOLE_API_URL` 各环境取值与 `web/` 部署方式已定（本文件 §2、§3）。
- `docs/api/v1-contract.md` §1：Base URL 域名占位 `<domain>` 与 staging 前缀见本文件 §1/§2。
- `docs/architecture/ops-console.md` §8 悬挂点：`ops-api` Host/入口/`OPS_API_URL`/副本与资源已定（本文件 §2、§5）。
- `docs/operations/runbook.md`：补发布回滚（gateway-canary）、证书、密钥轮换、spool 在 Pod 重启的丢失边界、migration 失败处理的命令/步骤。
- `docs/operations/testing-strategy.md` §8 悬挂点：部署/环境已由本文件定；CI 仍只起 Compose 测试栈。
- `docs/operations/deployment.md` 取代各文档中「部署票（未建）」的占位。

## 11. 悬挂点

- 具体云厂商/集群、托管 PG/Redis 的 SKU、LB 注解（内网 Gateway 的 Service 注解）与域名具体值——落地时在 `values-<env>.yaml` 与集群配置里填，不再单开票。
- 告警 IM 渠道具体 webhook 地址与值班表——ops 侧配置（SOPS secret）。
- 密钥轮换演练与证书自动签发的具体实现——实现阶段按 runbook 补命令细节。
- `gateway` spool 若要求计量绝对不丢，后续改 StatefulSet + PVC（不在 v1）。
