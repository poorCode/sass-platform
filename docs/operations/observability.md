# 可观测性规格

#12「可观测性、故障排查与开发者反馈闭环」的产出。上游依赖：#3 鉴权、#4 限流、#5 计量、#7 `/v1` 错误码表、#9 控制面 API、#10 数据面网关（降级策略与追踪传播）、#11 控制台 IA。技术约束来自 `docs/research/go-zero-gateway-capabilities.md`（go-zero 无内置 request-id；`DevServer` 默认开 pprof；`Verbose` 会缓存完整响应体）。

## 1. 三条链路

| 链路 | 服务 | 主要职责 |
|---|---|---|
| 数据面 | `gateway` | 请求处理、鉴权限流、流式转发、计量 `XADD` |
| 计量 | `usage` | 消费 `metering:events`、落 PG、聚合、对账、清理 |
| 控制面 | `console-api` | 会话、组织/项目/成员/Key、用量与调用记录查询、审计 |
| 运维面 | `ops-api` | `/ops/api`：模型目录/价格/配额/Org 开通/User 运维（仅内网；#19） |

## 2. 日志规范

- 全链路使用 go-zero `logx` **JSON 结构化日志**（生产 `Encoding: json`）。
- **统一字段**：

  | 字段 | 说明 |
  |---|---|
  | `ts`、`level`、`service`、`msg` | logx 标准字段 |
  | `trace_id`、`span_id` | OTel（logx 自动写入） |
  | `request_id` | `req_` + ULID，平台所有对外请求必带 |
  | `org_id`、`project_id`、`api_key_id` | 租户上下文（无则省略） |
  | `model`、`endpoint` | 请求维度 |
  | `http_status`、`error_code`、`latency_ms` | 结果维度 |

- **一条一请求**：请求完成时打**一条**摘要日志（`info`）；失败加 `warn`/`error` 并附内部错误详情（用 `logc.Error` 带 ctx）。
- **不记录**：请求/响应 body、**任何 SSE 帧内容**、`Authorization`、`Cookie`、`X-CSRF-Token`、密码（含哈希）、邀请令牌、API Key 明文（`sk-` 模式）。
  - 集中式脱敏 helper（如 `redact.Scrub`）对所有日志字段做兜底过滤，**附单元测试**（构造含 `sk-`、`Bearer`、cookie 的样例断言被替换为 `[REDACTED]`）。
  - 敏感类型实现 `logx.Sensitive` 的 `MaskSensitive()`。
- **禁用**：网关不开启 `Verbose: true`（会缓冲完整响应体）、不开启 `DetailedLogHandler`。
- 新增日志字段或新服务时，对照本表评审。

## 3. 指标

- 栈：**Prometheus + Grafana + Alertmanager**（单区域自建）。
- 暴露：`/metrics` 仅在内网端口暴露；go-zero `DevServer` 的 **pprof 生产关闭**（或仅内网运维端口）。落点（#18）：`DevServer` 显式 `Port: 6060`、`EnableMetrics: true`、`EnablePprof: false`（staging/prod），仅集群内 `*-metrics:6060` 由 monitoring Prometheus 抓取；日志 stdout JSON 保留 30 天；OTel → Tempo 保留 14 天（prod 10%、staging/local 100%）；配置即代码在 `deploy/monitoring/`。
- 内置指标：go-zero HTTP 指标（`http_server_requests_duration_ms` 等）。
- **业务指标**（自建，prometheus client）：

### 3.1 数据面（`gateway`）

| 指标 | 维度 |
|---|---|
| 请求量 | endpoint、model |
| 错误率 | 分类：平台拒绝 4xx / 429 限流 / 5xx 上游 |
| 延迟 P95 | endpoint |
| **TTFT P95**（流式首帧） | model |
| 流式中断率 | endpoint |
| 进行中并发 | — |
| 熔断器打开实例数 | — |
| 鉴权 Redis 回源次数 | — |

### 3.2 上游 Router

- 按实例：错误率、延迟、熔断状态。

### 3.3 计量（`usage`）

- `metering:events` 流长度、消费者 lag（pending 数）、`XADD` 失败次数、磁盘 spool 文件数、死信 stream 长度、每日对账差异（额度/汇总重建失败）。

### 3.4 控制面（`console-api`）

- 5xx 率、登录失败率、会话 Redis 回源次数、客户端错误上报次数（§6）。

### 3.5 基础设施

- PG / Redis 可用性、连接池耗尽。

## 4. 告警（初版阈值，可调）

| 信号 | 条件 | 说明 |
|---|---|---|
| 5xx 率 | > 1% 持续 5min | 平台内部错误/上游错误合计 |
| P95 延迟 | > 5s 持续 5min | 数据面 |
| TTFT P95 | > 10s 持续 5min | 流式 |
| 路由熔断 | 任一熔断器打开持续 1min | 按实例 |
| 429 限流命中突增 | > 3× 基线（10min） | 可能是配额/算法问题或滥用 |
| 限流 fail-open | 任意 fail-open 计数（1min） | Redis 限流存储不可用，请求被放行未限流（ADR-0007） |
| 计量 lag | > 10 分钟 | 消费者滞后 |
| 死信 stream | > 0 | 事件无法消费 |
| `XADD` 失败 | > 0 | 计量事件没写进 Redis |
| spool 文件数 | > 0 持续 5min | 直写 PG 也失败 |
| 每日对账差异 | > 0.1% | 月度额度/日汇总重建差异 |
| PG/Redis 不可用 | > 1min | 基础设施 |
| 登录失败率 | 10min 突增 | 可能是撞库 |

- **每条告警带 runbook 链接**（`docs/operations/runbook.md` 对应小节）。
- **「静默丢计量」信号必须告警**：`XADD` 失败、死信、spool、对账差异——它们不出现在用户可见错误上。
- 告警路由到 IM/邮件（已由 #18 定：`deploy/monitoring/` 配置即代码，默认值班 IM 群通用 webhook + 可选邮件，见 `docs/operations/deployment.md` §4）。

## 5. 分布式追踪

- OTel + W3C `traceparent` 全链路（go-zero 默认 propagator：TraceContext + Baggage）。
- **span 划分**：

```
gateway: POST /v1/chat/completions (server span，流式持续到流结束，带 ttft_ms 属性)
  ├─ auth            (Redis GET / PG 回源)
  ├─ quota           (Lua 限流)
  ├─ router.forward  (client span，注入 traceparent 给 Router；Router 若不接 OTel 则在此结束)
  └─ meter.enqueue   (XADD)
usage: consume → db.insert → aggregate
console-api: 每个 handler 一个 server span
```

- **`trace_id` 与 `request_id` 分离**（ADR-0017）：
  - `request_id`：**永远存在、不采样**，写入所有日志、响应头、CallRecord/UsageEvent，是开发者与排障的**主键**；
  - `trace_id`：只服务调用链耗时分解，**默认 10% head-based 采样**（`ParentBased(TraceIDRatio)`），预发/测试 100%，采样率为配置项。
- 错误请求不依赖采样：日志与指标全量可见。
- 日志同时带 `trace_id`（logx 自动）与 `request_id`（自定义字段）；**不要**用 trace_id 当业务主键（采样、重启、客户端传入都会变）。

## 6. 控制台前端错误上报

- Next.js `app/error.tsx` + 全局 `window.onerror` / `unhandledrejection` → 去重（同一错误只报一次）后 `POST /console/api/client-errors`（**additive 新端点，见 `docs/api/console-api.md` §2.1**）：`{route, message, stack?, request_id?, user_agent}`。
- 端点**不需要登录**，按 IP/会话限流；写一条结构化日志 + 计数器指标，**不落库、不存 PII**（不接收 email/姓名/输入内容）；上报失败静默，不影响页面。白名单收字段 `{route, message≤1KB, stack≤8KB, request_id?, user_agent≤512}`（忽略多余键）、`route` 拒绝绝对 URL、日志前过 `redact.Scrub`、不存 IP（#20、`docs/operations/audit-and-privacy.md` §4.3）。

## 7. 开发者侧反馈闭环

### 7.1 错误目录（单一事实来源）

- 来源：`docs/api/v1-contract.md` §5 错误码表；维护一份 **`error-catalog` 数据**（`code` → 中文说明、建议动作、是否可重试），从契约文档生成/校对（契约是源头，目录是呈现）。
- 呈现位置：控制台 `/docs` 错误码页；调用记录详情里的错误码解释。
- 示例：`rate_limit_exceeded` → 「按 `Retry-After` 退避重试」；`quota_exceeded` → 「本月额度用尽，重试无意义；联系平台调整或等下月 UTC 1 日重置」；`api_key_revoked` → 「在控制台创建新的 API Key」。

### 7.2 调用记录详情（控制台）

展示：`request_id`（复制）、状态码、错误码 + 中文说明 + 建议动作、耗时、TTFT、token 快照（输入/输出/缓存/总计）、是否计量与 `usage_note`（估算原因）、上游错误摘要（脱敏）、发生时间（本地时区）、**「复制排查信息」按钮**（`request_id` + 时间 + 模型 + 错误码，一键复制）。

### 7.3 排查路径（写进文档页）

1. 从响应头 `x-request-id` 取得 request id；
2. 在控制台「调用记录」按 request id 搜索；
3. 看错误码中文说明与建议动作；
4. 仍无法解决：带着 request id 联系支持。

### 7.4 支持入口

- 控制台侧栏/页面底部「需要帮助？」→ 可配置支持邮箱（`mailto:` 带预填主题含 request id）或支持链接。
- **v1 不做工单系统**。

## 8. 悬挂点

- 告警路由渠道（IM/邮件）、Grafana 仪表盘 JSON、runbook 各场景的细节——实现阶段补。
- Router 侧是否接 OTel（不接则 `router.forward` span 结束于网关）。
- ~~部署票：`/metrics` 内网端口、`DevServer` 关闭方式、各服务日志采集。~~ → 已由 #18 定稿：`docs/operations/deployment.md` §4。
