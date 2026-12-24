# 可观测性三件套；`request_id` 与 `trace_id` 分离，request_id 必带不采样

可观测性采用 OTel（W3C `traceparent`）+ Prometheus 指标 + go-zero `logx` JSON 结构化日志。`request_id`（`req_` + ULID）与 `trace_id` 分离：**`request_id` 永远存在、不采样**，写进所有日志、响应头、CallRecord/UsageEvent，是开发者与排障的主键；**`trace_id`** 只服务调用链耗时分解，默认 10% head-based 采样（预发/测试 100%），采样率可配。日志不记录请求/响应 body 与任何 SSE 帧内容，敏感字段集中脱敏。

## Considered Options

- **用 `trace_id` 作为排障主键**：少一个 ID，但采样会丢（10% 采样下多数请求无 trace）、重启/客户端传入会导致不稳定，且 OpenAI 兼容客户端认 `x-request-id`。未采用。
- **100% 追踪采样**：全量调用链，但成本与存储随流量线性增长，低量期后再评估。未采用。
- **只靠日志、不做指标/追踪**：排障只能逐条 grep，无法看趋势与告警。未采用。

## Consequences

- 每个请求有一条摘要日志、一个 CallRecord；request_id 可查、可复制、可给支持。
- trace 可能缺失（未采样）；排障先看 request_id，再看 trace。
- 告警与指标不依赖采样；错误率/延迟等指标全量。
- 日志字段规范与脱敏 helper 需代码评审对照（`docs/operations/observability.md` §2）。