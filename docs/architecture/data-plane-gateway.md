# 数据面网关架构

#10「数据面网关架构与上下游故障处理」的产出。上游依赖：#3 鉴权（Redis 单次 GET）、#4 限流（Redis Lua、fail-open）、#5 计量规则、#6 目录权威性、#7 `/v1` 契约；技术约束来自 `docs/research/go-zero-gateway-capabilities.md`（go-zero 1.9.2 基线）。

## 1. 形态与职责

- 部署单元 **`gateway`**：go-zero `rest.Server` 自建流式代理 handler，**不用 `gateway` 包**（写死 JSON Content-Type、不 Flush、3s 超时、静态路由），**不用 `httputil.ReverseProxy`**（需要完全控制字节流以注入/剥离 usage chunk 与 error 帧）。
- 路由**显式逐条注册**（`patRouter` 不支持 `*`）：`POST /v1/chat/completions`、`POST /v1/embeddings`、`GET /v1/models`、`GET /v1/models/:id`。
- 请求 body 不经过 `httpx.Parse`（8MB 限制 + 强类型不适合代理）：以 `http.MaxBytesReader` 限长读取原始 body（覆盖 chunked），只做最小解析（`model`、`stream`、`stream_options`）用于前置校验与计量预占，其余原样透传。
- 无状态，水平扩缩容。

## 2. 请求处理管线

```
请求
 → RequestID 中间件（req_ + ULID，写 ctx/logx，所有响应带 x-request-id）
 → 校验 X-Client-Request-Id（非法 → 400 invalid_request）
 → 鉴权（Redis GET apikey:auth:<sha256>，未命中/出错回源 PG，fail-closed；错误语义按 #3）
 → 目录校验（model 必须是目录 active/deprecated；否则 404 model_not_found）
 → 配额/限流（#4：并发 → RPM → TPM 预占 → 月度额度，单 Lua；个人 Key 且模型 pt 倍率 > 0 时同一 Lua 追加第 5 维「个人 pt 额度」，见 ADR-0023）
    · 个人 pt 预占 = ptcalc.ReservePT(请求时快照当前价格/倍率, 输入估算, min(max_completion_tokens, 模型最大输出))；不扣预算模型（倍率 0）跳过该维度
    · 个人额度来源：PG personal_quotas（无行取默认 200 pt）+ Redis 短 TTL 缓存 quota:personal:cfg:<org_id>:<user_id>
 → 转发 Router（超时/重试/熔断/连接池，见 §3）
 → 流式或非流式回写（§4）
 → 结束时：校正 TPM/月度额度、按「实际 pt − 预占 pt」校正个人 pt（实际 pt 用同一请求快照价格/倍率与 ptcalc.EventPT 由实际/估算 usage 计算）、释放并发租约、发计量事件（§6）
```

**鉴权同时识别 Project API Key 与 Personal API Key**（ADR-0023）：同一 Redis 单次 `GET apikey:auth:<sha256>` 路径（正缓存 60s / 负缓存 5s，未命中或 Redis 出错回源 PG fail-closed）。先查 `api_keys`，未命中再查 `personal_api_keys`（同时加载绑定的 `projects`、归属 `memberships` 与 `users` 状态）。缓存条目带 `key_kind`（`project` | `personal`；旧条目无该字段按 `project` 兼容解码）、`user_id`、`membership_status`、`user_status`。`Principal` 增加 `UserID` 与 `Personal` 标记；个人 Key 调用走与 Project Key 相同的后续管线，以绑定 Project 身份计入用量。

个人 Key 可用条件与错误语义（判定顺序：Key 状态 → Membership/User → Project → Org）：个人 Key 只有 `active` → `revoked`（终态）两种状态，无 `disabled`、无到期；`active` 可用，`revoked` → 401 `api_key_revoked`，其他状态 → 401 `invalid_api_key`；Membership 非 `active`（被移除/退出）或 User 非 `active`（被停用）→ 401 `invalid_api_key`（**不**自动改 Key 状态，重新加入/启用后恢复）；绑定 Project 归档/删除 → 403 `project_archived`；Org 挂起 → 403 `organization_suspended`；Org 删除 → 401 `invalid_api_key`。Project API Key 保持 `active ↔ disabled`、`revoked` 与 `expires_at` 到期（`api_key_expired`）语义。鉴权命中后 `last_used_at` 对个人 Key 更新 `personal_api_keys`。

即时性：Personal API Key 创建/重置、Membership 移除/退出/重新接受邀请、User 停用/启用、绑定 Project 归档/恢复/删除、Org 挂起/恢复，均在写路径提交后删除对应 `apikey:auth:<sha256>` 缓存（`apikey.InvalidateAuthCache`）；漏删由 60s 正 TTL 兜底。

## 3. 上游 Router 契约与客户端配置

- **协议**：HTTP(S) 的 OpenAI-compatible 上游，与对外同一 wire format。网关把请求里的 `model` 换成目录里的 `router_model_id`；`Authorization` 替换为内部服务凭据头（如 `X-Platform-Service-Token`，值来自部署密钥）；附带 `x-request-id` 与 W3C `traceparent`。
- **服务发现**：静态 `endpoints` 列表（K8s Service DNS 或 `ip:port`）；网关内 round-robin + 失败驱动的健康状态；**不引入 etcd/注册中心**。地址变更走部署（§7）。
- **超时阶梯**：
  | 阶段 | 值 |
  |---|---|
  | 连接（含 TLS 握手） | 1s |
  | 非流式总超时 | 300s |
  | 流式首字节/首帧 | 60s |
  | 流式帧间空闲 | 120s |
  | 单请求总上限 | 30min |
  （均可用配置覆盖）
- **重试**：**仅当尚未从上游收到任何响应字节**（dial 失败/连接被拒/请求未发出）时，换实例重试 **1 次**，携带同一 `x-request-id` 供 Router 幂等去重；收到首字节后的任何失败（5xx、流中断）**不重试**。
- **熔断**：每个 Router 实例一个 `core/breaker` 自适应熔断器；打开时快速失败 `503 service_unavailable` + `Retry-After: 1` + `x-should-retry: true`。
- **连接池**：`MaxIdleConnsPerHost=100`、`MaxConnsPerHost=500`、`IdleConnTimeout=90s`（可配置）；上游走 **HTTP/1.1**（避免 HTTP/2 流控/多路复用干扰 SSE 长流）；响应头超时由逐请求 ctx 控制。

## 4. 流式转发（SSE）

- 向 Router 请求时**强制** `stream_options.include_usage: true`（客户端已要求则透传；未要求则加上）。
- 网关逐帧读取 Router 的 SSE，**原样转发**（`data:` 前缀、帧顺序、chunk JSON 逐字节保留）；唯一的改写：**客户端未要求 usage 时丢弃 `choices: []` 的 usage chunk**；`[DONE]` 原样透传。
- 解析只取最小必要字段：usage chunk 的 `usage`、error 帧、`data: [DONE]`；不做全量 JSON 重序列化。
- **TTFT**：首帧到达时间记入 CallRecord 的 `ttft_ms`。
- **客户端断连/取消**：`r.Context()` 取消 → 关闭到 Router 的连接 → 已收到内容按 #5 计量（`status: interrupted`、`estimated` 视上游是否已回 usage）。
- **上游中途错误**：Router 在流中发 error 帧、或断流 → 网关向客户端发 `data: {"error":{...}}` 帧（按 #7 映射、含 `request_id`）后关连接、**不发 `[DONE]`**。
- **帧间空闲超时**（120s）：同上，发 `upstream_timeout` 语义的 error 帧后关连接。
- 非流式：读取上游完整 JSON 响应，校验/补全 `usage`（缺失则按 #5 估算并回填），转发给客户端；响应体解析后转发（非流式才做 JSON 解析）。

## 5. 请求 ID 与追踪

- 中间件在**鉴权之前**生成 `x-request-id`（`req_` + ULID），写入 ctx 与 `logx` 字段；**所有响应**（含 401/429/5xx/流式，包括中途 error 帧的 `request_id`）都带该值。
- 转发 Router 时带 `x-request-id` + W3C `traceparent`（OTel propagator 注入）。
- Router 响应里的 `x-request-id`（若有）记入 CallRecord 的 `upstream_request_id`；客户端 `X-Client-Request-Id` 校验后回显并记入 `call_records.client_request_id`。
- OTel trace id 与 `request_id` 独立：日志同时带 `trace`/`span`（logx 自动）与 `request_id`（自定义字段）。

## 6. 计量事件的异步链路

- 请求结束时，网关组装一条事件（`UsageEvent` + `CallRecord`）**`XADD` 到 Redis Stream `metering:events`**；Redis 已在热路径，无新组件。
- **`usage` 消费者**：consumer group 批量 `XREADGROUP` → 单事务 `INSERT ... ON CONFLICT (request_id) DO NOTHING` 两张明细表 + **仅插入成功时**增量汇总 → `XACK`；用 `XAUTOCLAIM` 回收 pending（消费者崩溃），超过重试上限进死信 stream + 告警；阻塞读用独立连接节点（go-zero `CreateBlockingNode`）。
- **丢失兜底**：`XADD` 失败 → 降级直接写 PG（短重试）；PG 也失败 → 写本地磁盘 spool 文件 + 告警，补偿任务择机重放。
- 原则：**计量与聚合永不让请求失败**；数据面请求路径上只有鉴权是硬前置。

## 7. 配置与数据热更新

- **服务配置**（超时、池、熔断阈值、Router 静态地址）：`conf.MustLoad` 启动加载，**变更走重新部署**；不做文件 watch / etcd。
- **模型目录、价格、默认配额**：进程内**全量快照**（`atomic.Value`），每 30s 从 PG 刷新；控制面/运维页面写 PG 后往 Redis 自增 `catalog:version`，网关每秒比较 version 发现变化即刷新；最坏 30s 兜底。启动时预加载，加载失败沿用上次成功缓存，无缓存才 503 `service_unavailable`。
- **快照内容**（个人额度所需）：每个可调用模型携带 `pt_multiplier_micro` 与**当前生效**的 `ModelPrice`（`input_price`、`output_price`、`cache_read_price`，半开区间 `[effective_from, effective_to)` 命中快照加载时刻，时刻由注入的时钟提供）；个人 pt 预占/实际 pt 均使用请求开始时的快照价格与倍率（与计量账本的口径一致：价格按事件时间匹配，倍率随 `UsageEvent.pt_multiplier_micro` 携带请求时快照，见 ADR-0024；倍率/改价对进行中的请求不追溯）。
- **个人额度配置**：不放进目录快照（对 ADR-0012 的有意偏离，见 ADR-0024），由限流器按请求读取 `personal_quotas`：Redis 键 `quota:personal:cfg:<org_id>:<user_id>`（短 TTL 10s，值 = `monthly_pt_micro` 字符串）命中即用，未命中/Redis 出错回源 PG 并回填（经 tenant-scoped 仓储读取）；无行取 `PersonalQuota.DefaultMonthlyPTMicro`（默认 200 pt），显式 `0` = 禁止调用；`PATCH /members/:id/personal-quota` 与提额批准提交后删除该键，下一个请求即按新额度判定。
- 限流/鉴权键即查即用。

## 8. 无状态扩展、部署与优雅关闭

- 部署单元（#2、#19）：`gateway`（公网 `/v1`）、`console-api`（仅集群内，由 `web` 反代 `/console/api`）、`usage`（内网消费者 + 清理/对账定时任务）、`ops-api`（仅集群内，由 `web` 反代 `/ops/api`，见 `docs/architecture/ops-console.md`）、`web`（公网 `console.<domain>` 与内网 `ops.<domain>`）；各自独立镜像与伸缩。拓扑/入口/资源见 `docs/operations/deployment.md`。
- **优雅关闭**：SIGTERM → 先从负载均衡摘除 → 已有请求最多 **60s** 完成；流式长请求 60s 后强制取消并写 `interrupted` 计量事件；处理完再退出（`proc.ShutdownConf.WaitTime` 相应调大）。
- 健康检查：`/healthz`（进程存活）、`/readyz`（预热完成 + Redis/PG 可达）。
- go-zero `DevServer` 的 pprof 生产关闭或仅内网端口暴露。

## 9. 发布与灰度

- 滚动发布一次替换 25% 实例，新实例 `/readyz` 通过后再摘旧实例。
- **按 Project 灰度**（载体见 `docs/operations/deployment.md` §6.2）：`gateway-canary` Deployment + Redis Set `canary:projects`（`opsctl canary add|remove|list`）；稳定 `gateway` 鉴权识别 Project 后在名单内则把原始请求转发给 `gateway-canary`（`X-Canary-Hop: 1` 防环，canary 侧完整执行管线不再转发）；观察 15–30 分钟关键指标（错误率、P95、TTFT、上游错误、计量积压）后把 canary 镜像滚动晋升；回滚清空名单 + 回退 canary 镜像。不做按流量百分比的随机灰度。
- 数据库迁移向前兼容（先加列/表再用，旧列下个版本再删）。
- **回滚**：镜像回退即可（无状态）；目录与配置在 PG 里独立于代码版本。

## 10. 上游错误到平台错误码的映射

| Router 侧 | 平台响应（#7 envelope） |
|---|---|
| 连接失败/拒绝/协议错误（重试 1 次后仍失败） | `502 upstream_error` |
| 超时（连接后无响应/首字节超时） | `504 upstream_timeout` |
| 400，且 `error.code` 属于 #7 表（`context_length_exceeded`、`unsupported_parameter` 等） | 保留该 code（400 `invalid_request_error`） |
| 400，其余 | `400 invalid_request` |
| 401 / 403（内部凭据问题） | `502 upstream_error`（不暴露为客户端 401/403）+ 告警 |
| 404（目录与 Router 漂移） | `502 upstream_error` + 告警（对外以目录为准，见 #6） |
| 429（上游 provider 限流） | `503 service_unavailable` + `x-should-retry: true` + 透传 `Retry-After`（缺省 1s） |
| 500 / 502 | `502 upstream_error` |
| 503 | `503 service_unavailable`（`x-should-retry: true`） |
| 504 | `504 upstream_timeout` |
| 流中途 error 帧/断流 | 以 `data: {"error":...}` 帧结束（映射同上表），不发 `[DONE]` |

- 上游 OpenAI error envelope 的 `error.code` 若属于 #7 表则保留；否则归并到上表平台 code；`error.message` 重写为平台可读文本，不透传上游内部信息；`error.param` 尽量保留。

## 11. 依赖故障降级

| 依赖 | 故障时行为 |
|---|---|
| 鉴权 Redis | 回源 PG（fail-closed，#3） |
| 限流/并发/额度 Redis | **fail-open** 放行 + 告警（#4） |
| PG 读取目录/配额 | 用上次成功加载的缓存；无缓存才 `503 service_unavailable` |
| Router 全挂/全部熔断 | `503 service_unavailable` + `Retry-After: 1` + `x-should-retry: true` |
| 计量 `XADD` / PG 写 | 请求照常完成；XADD 失败直写 PG，PG 失败写磁盘 spool + 告警（§6） |
| `usage` 消费者滞后 | 不影响数据面；监控 lag 告警 |

## 12. 关键时序图

### 12.1 流式请求（正常）

```
Client            gateway                             Redis          PG          Router          usage
  |--POST /v1/chat--->|                                  |             |             |              |
  |                   |--生成 req_id, 记 ctx----------->|             |             |              |
  |                   |--GET apikey:auth:<sha256>------->|             |             |              |
  |                   |<----key/project/org 状态---------|             |             |              |
  |                   |--Lua: 并发/RPM/TPM预占/月度/个人pt->|             |             |              |
  |                   |--读目录快照（内存 atomic）--------|             |             |              |
  |                   |--POST Router (stream=true, include_usage=true, x-request-id, traceparent)--->|
  |                   |<--200 text/event-stream-------------------------------------|              |
  |<--200 x-request-id| 逐帧转发（剥离 usage chunk 若客户端未要）                     |              |
  |<--data: chunk-----|<........................................data: chunk.........              |
  |                   |--首帧到达记 ttft_ms--------------------->|             |              |
  |<--data: [DONE]----|<--data: [DONE]---------------------------------------------|              |
  |                   |--校正 TPM/月度/个人pt、释放租约---->|             |             |              |
  |                   |--XADD metering:events (UsageEvent + CallRecord)----------------------------->|
  |                   |                                                   XREADGROUP → 事务落 PG → XACK
```

### 12.2 流中途失败 / 客户端断连

```
Client --断连--> gateway: r.Context() 取消
  → 关闭到 Router 的连接（Router 侧取消生成）
  → 写 CallRecord(status=interrupted, metered=true, usage_note=...)
  → UsageEvent: 输入按请求计，输出按已收到部分（缺 usage 则 estimated=true）
  → 校正 TPM/月度（差值）、释放并发租约 → XADD

Router 中途断流/error 帧 → 网关发 data: {"error":{...}} → 关连接（不发 [DONE]）
  → CallRecord(metered=true, error_code=upstream_error/upstream_timeout) + 计量按 interrupted 规则
```

### 12.3 限流超限

```
gateway → Lua 返回超限维度 → 429 + code（rate_limit_exceeded / concurrency_limit_exceeded / quota_exceeded）
  + x-ratelimit-* + Retry-After/retry-after-ms + x-should-retry（quota_exceeded=false）
  + CallRecord(metered=false, error_code=...) → XADD
```

## 13. 悬挂点

- #12：指标与告警名称、日志字段规范、追踪 span 划分、runbook。
- ~~部署票（未建）：域名/TLS、负载均衡、环境划分、密钥管理、副本数与资源配额、`ops` 运维页面的部署位置~~ → 已由 #18 定稿：`docs/operations/deployment.md`、ADR-0021（K8s + Helm、Higress Gateway API、SOPS+age、三环境、副本/资源/伸缩、gateway-canary 灰度）。
- ~~goctl/go-zero 版本：仓库基线 1.9.2，本机 goctl 1.11.0 / Go 1.24.10 与文档基线不一致，落地前需确认版本策略（见调研 §1.2）。~~ → 已由 #16 定稿：ADR-0018（Go 1.26.12、goctl/go-zero v1.11.0）。
