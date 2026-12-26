# 负载测试与上线演练报告（模板 / 待人工）

IMP-19 记录文件。仓库分支内**无真实集群、无 `sops`/`age`、无 `k6`**，因此以下章节均为**待人工执行**的模板：
不要填写未实际执行的结果。每次在 staging / prod 执行后，由执行者在对应章节追加一条带日期的记录（保留历史记录，不覆盖）。
命令细节见 `docs/operations/runbook.md` §3；验收检查单见 `docs/operations/deployment-checklist-archive.md`。

通用记录字段：
- 日期（YYYY-MM-DD）：
- 环境（staging / prod）：
- 镜像 SHA（short 7 位）：
- 执行人：
- 关联 PR / issue：
- 结论（pass / fail / pass with notes）：

---

## a. 负载测试（staging，`scripts/load/`）

脚本为骨架（无阈值断言，见 `scripts/load/README.md`）；在 staging 的 Compose 等价环境或指向 staging 网关运行时，记录观测数值作为基线。
运行前提：`k6` 已安装（本地未安装，**待人工执行**）；准备测试用 Project 的 API Key 与受控上游 `cmd/fakerouter`（或 staging Router）。

| 脚本 | 场景 | 参数 | p50 | p95 | p99 | 错误率 | 备注 |
|---|---|---|---|---|---|---|---|
| `scripts/load/gateway-concurrency.js` | `POST /v1/chat/completions` 并发 | `BASE_URL` / `API_KEY` / `MODEL`（脚本内固定 `stages`：1→20→20→0 VU） | | | | | 关注 5xx、并发租约计数一致 |
| `scripts/load/rate-limit-429.js` | 超过 RPM/TPM 的持续请求 | `BASE_URL` / `API_KEY` / `MODEL` / `VUS` / `DURATION` | | | | | 预期 429 `rate_limit_exceeded` + `x-ratelimit-*` + `Retry-After`，无 5xx |
| `scripts/load/streaming-ttft.js` | `stream: true` 混合非流式 | `BASE_URL` / `API_KEY` / `MODEL` / `VUS` / `DURATION` | | | | | 关注 `stream_duration_ms` p95、流完整率（TTFT 需流式 k6 客户端，见 README） |

示例命令：

```sh
k6 run -e BASE_URL=https://api.<staging-domain> -e API_KEY=sk-... -e MODEL=<model> scripts/load/gateway-concurrency.js
k6 run -e BASE_URL=https://api.<staging-domain> -e API_KEY=sk-... -e MODEL=<model> -e VUS=30 -e DURATION=2m scripts/load/rate-limit-429.js
k6 run -e BASE_URL=https://api.<staging-domain> -e API_KEY=sk-... -e MODEL=<model> -e VUS=5 -e DURATION=2m scripts/load/streaming-ttft.js
```

**当前状态**：`pending human（需要 staging 环境与 k6；本地未执行）`。

### a.1 记录

_（执行后追加：日期 / 环境 / SHA / 参数 / p50 p95 p99 / 错误率 / 结论）_

---

## b. 灰度演练（`gateway-canary`，staging → 可选 prod）

前置：`canary.enabled=true`（staging `values-staging.yaml`），`gateway-canary` Deployment 就绪，网关按 Redis Set `canary:projects` 分流。

```sh
opsctl canary add <project_id> -dsn "$DATABASE_URL" -redis "$REDIS_ADDR"   # 加入灰度 Project
opsctl canary list -dsn "$DATABASE_URL" -redis "$REDIS_ADDR"
kubectl -n <ns> get pods -l app.kubernetes.io/component=gateway-canary -o wide
# 观察 15–30 分钟：gateway 与 gateway-canary 的 5xx 率 / p95 / TTFT / 429 / 日志错误
kubectl -n <ns> logs deploy/gateway-canary --tail=200
opsctl canary remove <project_id> -dsn "$DATABASE_URL" -redis "$REDIS_ADDR" # 清空灰度
```

记录字段：Project ID、加入时间、清空时间、观察时长（需 15–30 min）、gateway-canary 与 stable 的 5xx/p95/TTFT 对比、是否出现重复计量或路由异常（`call_records` / `usage_events` 按 `request_id` 核对）、结论。

**当前状态**：`pending human（需要集群；未执行）`。

### b.1 记录

_（执行后追加）_

---

## c. 回滚演练（staging）

两种路径任选其一或都做（chart 变更或镜像回退）：

1. `helm rollback sass-platform <revision> -n <ns>` → `kubectl -n <ns> rollout status deploy/gateway` → 验证 `/readyz` 与指标回落。
2. 重跑上一 SHA：`gh workflow run release.yml -f environment=prod -f sha=<prev_sha>`（prod 需 `prod` environment 审批；staging 自动部署上一 SHA）。

记录字段：回滚前 revision / SHA、目标 revision / SHA、触发方式、回滚耗时（开始到 gateway 就绪）、回滚后 `/readyz`、5xx/latency 恢复时间、切换窗口内 `call_records`/`usage_events` 缺口核对、结论。

**当前状态**：`pending human（需要真实 Helm release 与集群；未执行）`。

### c.1 记录

_（执行后追加）_

---

## d. SOPS 密钥轮换演练（含 `X-Platform-Service-Token` 双值窗口）

步骤见 `docs/operations/runbook.md` §3.3；`deploy/secrets/README.md` 为密钥清单。本仓库当前提交的 `staging.enc.yaml` / `prod.enc.yaml` 是**明文占位模板**（`REPLACE_ME_*`），尚未真实加密。

演练范围（选一个 staging 密钥或专门演练 token）：
1. `sops deploy/secrets/staging.enc.yaml` 更新值（或 `sops --encrypt --in-place`），PR 合并 → staging 自动部署。
2. 若为 `X-Platform-Service-Token`：通知 Router 团队开启双值（旧+新）→ 平台部署新值 → 观察 24h（401/403/5xx）→ Router 移除旧值。
3. 滚动重启并核对 `kubectl -n <ns> rollout status deploy/gateway`、`/readyz`、Secret key 已注入（不打印值）。

记录字段：轮换的 key 名（不记录值）、是否 `X-Platform-Service-Token`、Router 双值窗口开始/结束时间、部署 SHA、观察时长与指标、是否出现鉴权失败、回滚动作（如有）、结论。

**当前状态**：`pending human（需要 sops/age 私钥、GitHub Environment secrets 与 Router 团队；未执行）`。

### d.1 记录

_（执行后追加）_

---

## e. `migrate` 失败处理演练（staging，可专用演练环境）

步骤见 `docs/operations/runbook.md` §3.5。在 staging 用一次受控的失败迁移（或人为占住 advisory lock / 插入失败语句的试验迁移）验证：
- Helm `pre-upgrade` hook 失败后升级中止，旧 Pod 保持运行；
- `kubectl -n <ns> logs job/migrate` 可见失败原因；
- `pg_locks` advisory lock 检查、`schema_migrations` 查询；
- 修复方式：向前新增迁移并重新发布；或在兼容窗口内 `helm rollback` 旧镜像；**不回滚 DB**。

记录字段：演练时间、环境、注入的失败类型、Helm 行为、恢复步骤与耗时、数据一致性核对（`schema_migrations` / 审计写入）、结论。

**当前状态**：`pending human（需要集群与 PostgreSQL 实例；未执行）`。

### e.1 记录

_（执行后追加）_

---

## f. 证书续期演练（staging）

步骤见 `docs/operations/runbook.md` §3.2 与 `docs/operations/deployment.md` §3.3。
- cert-manager 路径：`cmctl renew <cert> -n <ns>` → `cmctl status certificate`；确认 Gateway 重新加载。
- 手动证书路径：更新 `deploy/secrets/<env>.enc.yaml` TLS 条目 → `sops` 加密 → PR → 部署 → `kubectl -n <ns> rollout restart deploy/sass-platform-gw`。
- 验证：`openssl s_client -connect api.<domain>:443 -servername api.<domain> < /dev/null 2>/dev/null | openssl x509 -noout -dates`。

记录字段：证书名称、续期方式（cert-manager / 手动 SOPS）、操作前后 `notBefore`/`notAfter`、Gateway 重新加载时间、客户端握手验证结果、结论。

**当前状态**：`pending human（需要集群、cert-manager 或 SOPS+age 私钥、真实域名；未执行）`。

### f.1 记录

_（执行后追加）_

---

## 状态汇总

| 章节 | 状态 | 阻塞原因 |
|---|---|---|
| a 负载测试 | pending human | 需要 staging 环境与 k6（本地未安装） |
| b 灰度演练 | pending human | 需要集群与可路由 Project |
| c 回滚演练 | pending human | 需要真实 Helm release 与集群 |
| d SOPS 轮换演练 | pending human | 需要 sops/age 私钥、GH Environment secrets、Router 团队 |
| e `migrate` 失败演练 | pending human | 需要集群与 PG |
| f 证书续期演练 | pending human | 需要集群 + 域名 + cert-manager/SOPS |

> 说明：本文件仅提供模板与执行记录位置；仓库内未执行上述任何演练，也未填入任何虚构结果。执行后请把对应章节的状态改为 `done（YYYY-MM-DD）` 并在 `docs/operations/deployment-checklist-archive.md` 的执行记录列回填。
