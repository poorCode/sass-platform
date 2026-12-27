# 对外 `/v1` API 契约（草案）

面向外部开发者的 OpenAI-compatible 数据面契约。本文件是 #7「对外 /v1 API 契约与版本演进策略」的产出；字段细节依据 `docs/research/openai-compatible-api.md`（分支 `research/openai-compatible-api`）。

## 1. 基础约定

- Base URL：`https://api.<platform-domain>/v1`（prod `api.<domain>`、staging `api.staging.<domain>`；域名占位与入口见 `docs/operations/deployment.md` §1/§2）
- 认证：`Authorization: Bearer sk-...`（API Key，见 #3）
- 请求体：`Content-Type: application/json`
- 响应体：`application/json`（流式为 `text/event-stream`）
- v1 开放的端点只有三组；其余 OpenAI 端点（Responses API、images、audio、files、Batches 等）一律 `404` `not_found_error`

## 2. 端点

### 2.1 `POST /v1/chat/completions`

请求字段（透传给 Router；平台只校验/消费以下字段）：

| 字段 | 类型 | 说明 |
|---|---|---|
| `model` | string，必填 | 目录中的对外模型名（`GET /v1/models` 返回的 `id`）；不在目录或未启用 → 404 `model_not_found` |
| `messages` | array，必填（≥1） | `{role, content, ...}`，`role` ∈ `developer/system/user/assistant/tool/function` |
| `stream` | bool，默认 false | 流式返回 SSE（见 §3） |
| `stream_options.include_usage` | bool | 仅 `stream: true` 时有效；为 true 时在 `[DONE]` 前追加一个 `choices: []` 的 usage chunk |
| 其余 OpenAI 字段 | — | `temperature`、`top_p`、`max_completion_tokens`、`tools`、`tool_choice`、`response_format` 等按 OpenAI 语义透传；上游不支持的参数返回 400 `unsupported_parameter` |

非流式响应 `200`：OpenAI `chat.completion` 对象（`id`、`object: "chat.completion"`、`created`、`model`、`choices[]`、`usage`）。`usage` 由平台/上游给出并用于计量（见 #5）。

流式响应 `200`：见 §3。

### 2.2 `POST /v1/embeddings`

请求：`model`（必填）、`input`（string / string[] / int[] / int[][]）、`encoding_format`（`float` 默认 | `base64`）、`dimensions`、`user`。
响应 `200`：`object: "list"`、`model`、`data[]`（`index`、`object: "embedding"`、`embedding`）、`usage{prompt_tokens, total_tokens}`。

### 2.3 `GET /v1/models`

- 返回 `object: "list"`，`data[]` 为 `{id, object: "model", created, owned_by}`；列出 `active` 与 `deprecated` 的目录模型（`disabled` 与 `retired` 不列出，见 #6）。
- 分页：`limit`（默认/最大 10000）、`order`（`desc` 默认）、`after`；响应带 `first_id`、`last_id`、`has_more`。
- `id` 即对外模型名（业务标识），`created` 为 Unix 秒，`owned_by` 为 Provider 标识。

### 2.4 `GET /v1/models/{id}`

返回单个 Model 对象；不存在或未启用 → 404 `model_not_found`。

## 3. 流式（SSE）语义

- `stream: true` → `Content-Type: text/event-stream; charset=utf-8`
- data-only SSE 帧：`data: <json>\n\n`，**不加 `event:` 字段**；chunk 的 `object` 为 `chat.completion.chunk`，同一请求所有 chunk 的 `id`/`created`/`model` 一致
- 结束帧：字面量 `data: [DONE]`
- `stream_options.include_usage: true`：`[DONE]` 前多一个 `choices: []`、带总 `usage` 的 chunk；其余 chunk 的 `usage` 为 `null`；未设置 `include_usage` 时 chunk 不含 `usage`
- **平台计量始终需要 usage**：无论客户端是否要求，网关都向上游请求 usage（必要时以 `include_usage` 方式），客户端未要时在网关侧剥掉 usage chunk
- **中途失败**：HTTP 200 之后若发生错误，发送一个 data 帧 `{"error": {...}}`（同一 envelope，含 `request_id`），随即关闭连接，**不发送 `[DONE]`**（与 OpenAI 观察到的行为一致；官方 SDK 在该帧上直接抛错）
- 上游中途断流且无错误信息时：同样以 error 帧结束（`code: upstream_error`，504/502 类语义用 `type`/`code` 区分）

## 4. 请求追踪

- 每个请求生成 `x-request-id`（`req_` + ULID），在**所有响应**（2xx、非 2xx、流式第一帧之前）的响应头返回；与 **CallRecord**（#5）关联
- 客户端可传 `X-Client-Request-Id` 请求头：ASCII、≤512 字符；不合法 → 400 `invalid_request`（`param: "X-Client-Request-Id"`）；合法则原样回显在响应头
- 错误 body 的 `error` 对象附加可选字段 `request_id`（additive；OpenAI Python SDK `extra="allow"` 忽略未知字段）
- 流式请求中途出错时，客户端凭响应头里的 `x-request-id` 在控制台查调用记录（#11）

## 5. 错误契约

### 5.1 Envelope

所有非 2xx 响应均为 `application/json`：

```json
{
  "error": {
    "message": "human-readable message",
    "type": "invalid_request_error",
    "param": null,
    "code": "invalid_request",
    "request_id": "req_01H..."
  }
}
```

- `type` 只用 OpenAI 四类：`invalid_request_error`、`authentication_error`、`permission_error`（403 用）、`not_found_error`、`rate_limit_error`、`server_error`、`service_unavailable_error`、`upstream_error`、`upstream_timeout`（后两者为平台扩展，`type` 字符串可容忍）
  > 注：调研文档列出的官方 `type` 含 `invalid_request_error`、`rate_limit_error`、`server_error`、`service_unavailable_error`，401 为 `authentication_error` 类，404 为 `not_found_error` 类；`permission_error` 属于 OpenAI 403 语义的合理命名。
- `code` 为平台错误码（见 5.2）；`param` 指出出错字段，没有则 `null`

### 5.2 平台错误码表

| HTTP | `type` | `code` | 含义 / 开发者动作 |
|---|---|---|---|
| 400 | `invalid_request_error` | `invalid_request` | 请求格式错误（JSON 非法、缺必填字段等）；修正后重试 |
| 400 | `invalid_request_error` | `context_length_exceeded` | 输入超出模型上下文窗口；缩短输入 |
| 400 | `invalid_request_error` | `unsupported_parameter` | 上游不支持该参数；去掉该参数 |
| 401 | `authentication_error` | `missing_api_key` | 缺少/格式错误的 `Authorization` 头 |
| 401 | `authentication_error` | `invalid_api_key` | 未知 Key（哈希未命中） |
| 401 | `authentication_error` | `api_key_disabled` | Key 被禁用；在控制台启用 |
| 401 | `authentication_error` | `api_key_revoked` | Key 已吊销；创建新 Key |
| 401 | `authentication_error` | `api_key_expired` | Key 已过期；创建新 Key |
| 403 | `permission_error` | `project_archived` | 项目已归档；不可调用 |
| 403 | `permission_error` | `organization_suspended` | 组织被挂起；联系平台 |
| 403 | `permission_error` | `model_not_allowed` | 模型不在该平台/项目的允许范围（预留） |
| 404 | `not_found_error` | `model_not_found` | 模型不存在或未启用 |
| 404 | `not_found_error` | `not_found` | 未知路径/资源 |
| 405 | `invalid_request_error` | `method_not_allowed` | 路径存在但方法不对 |
| 409 | `invalid_request_error` | `conflict` | 并发修改冲突（预留，控制面用） |
| 413 | `invalid_request_error` | `request_too_large` | 请求体超过大小上限 |
| 429 | `rate_limit_error` | `rate_limit_exceeded` | RPM 或 TPM 超限；按 `Retry-After`/`retry-after-ms` 退避重试 |
| 429 | `rate_limit_error` | `concurrency_limit_exceeded` | 并发请求数超限；稍后重试 |
| 429 | `rate_limit_error` | `quota_exceeded` | 月度 token 额度用尽；**重试无意义**（`x-should-retry: false`），次月 UTC 1 日重置 |
| 500 | `server_error` | `internal_error` | 平台内部错误；可重试 |
| 502 | `upstream_error` | `upstream_error` | 上游（Router/推理）返回无效响应 |
| 503 | `service_unavailable_error` | `service_unavailable` | 服务暂不可用（过载/维护）；可重试 |
| 504 | `upstream_timeout` | `upstream_timeout` | 上游超时；可重试 |

401 的五个 `code` 与 #3 的决议一致。429 的三种原因靠 `code` 区分（`quota_exceeded` 不应盲目重试）。`model_not_allowed` 为 #4/#6 可能的 per-project 模型允许列表预留，v1 不主动产生。

> 说明：**个人额度（Personal Quota）超限同样返回 429 `quota_exceeded`**（`x-should-retry: false`、无 `Retry-After`，`x-ratelimit-*` 仍为 Project 值），不新增错误码、不引入 402；`error.message` 区分个人额度（`Personal quota exceeded: monthly personal quota limit is <N> pt`）与 Project 月度额度（`Monthly token quota exceeded: monthly token quota limit is <N>`），见 `docs/data/quota-and-rate-limit.md` §4。

## 6. 限流响应头与重试约定

每个可计量的响应（成功与 429）带 OpenAI 风格请求/令牌配额头：

```
x-ratelimit-limit-requests
x-ratelimit-remaining-requests
x-ratelimit-reset-requests      # 如 "1s" / "6m0s"
x-ratelimit-limit-tokens
x-ratelimit-remaining-tokens
x-ratelimit-reset-tokens
```

- 429/503 响应带 `Retry-After`（整数秒 ≥ 1）与 `retry-after-ms`（毫秒）
- `x-should-retry`：`quota_exceeded`、以及所有 4xx（除 408/409/429）为 `false`；限流/上游类为 `true` 或省略
- 客户端重试建议：先看 `x-should-retry`，再看 `retry-after-ms`，再看 `Retry-After`，否则指数退避 + 抖动；官方 Python SDK 默认重试 2 次，覆盖 408/409/429/≥500
- **v1 不做 `Idempotency-Key`**：POST 非幂等，重试可能产生重复调用与重复计量；客户端只应为尚未开始处理的失败请求重试
- 头部数值为**请求作用域**还是 project 全局限额，由 #4 定；v1 先按 project 当前窗口值输出

## 7. 兼容性与版本演进

- `/v1` 只做**向后兼容的加法**：新增可选请求字段、响应中新增字段、新增错误码、新增端点
- 破坏性变更（改名/删除字段、改语义、改默认值、改状态码含义）只能通过 `/v2` 引入；`/v1` 与 `/v2` 并行运行
- 弃用流程：至少提前 **6 个月**在文档 changelog 公告，响应头带 `Deprecation` 与 `Sunset`，并通知受影响 **Organization** 的 Owner
- 模型下架/弃用是独立流程（见 #6）：`deprecated` 仍可调用并列在 `/v1/models`（目录文档标注弃用日期），`retired`/`disabled` 不在 `/v1/models` 中列出，调用返回 404 `model_not_found`
- 不改动的常量：`object` 常量（`chat.completion`、`chat.completion.chunk`、`list`、`model`、`embedding`）、`data: [DONE]`、`choices[].index/delta/finish_reason`、HTTP 状态类语义、`Authorization: Bearer`、错误 envelope 形状

## 8. 示例

非流式：

```bash
curl https://api.<domain>/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -H "X-Client-Request-Id: trace-abc-123" \
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"hello"}]}'
```

响应头含 `x-request-id: req_01H...`、`x-ratelimit-*`；响应体为 `chat.completion` 对象。

流式：

```bash
curl -N https://api.<domain>/v1/chat/completions \
  -H "Authorization: Bearer sk-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}'
```

```
data: {"id":"chatcmpl-...","object":"chat.completion.chunk","created":1730000000,"model":"gpt-x","choices":[{"index":0,"delta":{"role":"assistant","content":"Hi"},"finish_reason":null}],"usage":null}

data: {"id":"chatcmpl-...","object":"chat.completion.chunk","created":1730000000,"model":"gpt-x","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":null}

data: {"id":"chatcmpl-...","object":"chat.completion.chunk","created":1730000000,"model":"gpt-x","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":2,"total_tokens":7}}

data: [DONE]
```

流中途错误帧：

```
data: {"error":{"message":"upstream connection lost","type":"upstream_error","param":null,"code":"upstream_error","request_id":"req_01H..."}}
```

429 示例：

```
HTTP/1.1 429 Too Many Requests
Retry-After: 12
retry-after-ms: 12345
x-should-retry: true
x-ratelimit-limit-requests: 600
x-ratelimit-remaining-requests: 0
x-ratelimit-reset-requests: 12s
Content-Type: application/json

{"error":{"message":"Rate limit exceeded for requests per minute","type":"rate_limit_error","param":null,"code":"rate_limit_exceeded","request_id":"req_01H..."}}
```

## 9. 待其它票定稿的悬挂点

- #4：`x-ratelimit-*` 的窗口口径（RPM/TPM 滑动窗口具体算法、reset 字符串格式）、并发超限的 `Retry-After` 计算
- #5：`usage` 与 **UsageEvent**/**CallRecord** 的字段对应、`estimated` 情况下的响应表现
- #6：`/v1/models` 的 `created`/`owned_by` 具体取值、模型启用/下架流程
- #8/#9：控制面（`/console`）错误 envelope 是否复用本 envelope（建议复用并加 `request_id`）
