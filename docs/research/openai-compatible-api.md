# OpenAI-compatible API contract: endpoints, streaming, errors and rate limits

Research for issue #13. Every claim cites a primary source (OpenAI's published
OpenAPI spec, OpenAI developer docs, official SDK source, or relevant RFCs).

## Sources

- **OAS** — OpenAI OpenAPI spec, `openai/openai-openapi` @ `80fd06ea`
  (`main`, fetched 2026-12-23):
  <https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml>
- **SDK-PY** — `openai/openai-python` @ `81c165b9` (`main`, fetched 2026-12-23):
  <https://github.com/openai/openai-python/tree/81c165b9793f72bc6d5f1d55ba318b2adde8a27f>
- **SSE** — WHATWG HTML Living Standard, Server-sent events:
  <https://html.spec.whatwg.org/multipage/server-sent-events.html>
- **RFC 9110** — HTTP Semantics: <https://www.rfc-editor.org/rfc/rfc9110>
- **RFC 6585** — Additional HTTP Status Codes (429): <https://www.rfc-editor.org/rfc/rfc6585>
- **RFC 9457** — Problem Details for HTTP APIs (comparison only): <https://www.rfc-editor.org/rfc/rfc9457>
- **RateLimit draft** — `draft-ietf-httpapi-ratelimit-headers-12`:
  <https://datatracker.ietf.org/doc/html/draft-ietf-httpapi-ratelimit-headers>

---

## 1. Endpoints

### 1.1 `POST /v1/chat/completions`

**Request** — `CreateChatCompletionRequest`, required `model` and `messages`
(1+ items). Notable fields: `messages[].role` (`developer`, `system`, `user`,
`assistant`, `tool`, `function`) with content as string or content-part array;
`stream` (default `false`); `stream_options`; `temperature`, `top_p`, `n`,
`stop`, `presence_penalty`, `frequency_penalty`, `seed`,
`max_completion_tokens` (preferred) / deprecated `max_tokens`, `tools`,
`tool_choice`, `parallel_tool_calls`, `response_format`, `reasoning_effort`,
`store`, `metadata`, `service_tier`, `modalities`, `prediction`,
`web_search_options`, `prompt_cache_options`, `verbosity`
([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L50024)).

**Non-streaming response** `application/json` — `CreateChatCompletionResponse`:
top level `id`, `object` (`"chat.completion"`), `created` (unix seconds),
`model`, `choices[]` (`index`, `message{role, content, refusal, tool_calls,
annotations, function_call, audio}`, `logprobs`, `finish_reason`), `usage`
(`prompt_tokens`, `completion_tokens`, `total_tokens`, plus optional
`prompt_tokens_details` / `completion_tokens_details`), `service_tier`,
`system_fingerprint` (deprecated), `metadata`, `moderation`
([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L50431)).

`finish_reason` enum: `stop`, `length`, `tool_calls`, `content_filter`,
`function_call` (deprecated), or `null`
([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L50587)).

### 1.2 Streaming SSE format

- Triggered by `stream: true`; response content type is `text/event-stream`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2607)).
- Frames are data-only SSE (`data: <json>` lines separated by blank lines) —
  OpenAI's documented examples use no `event:` field; the stream is terminated
  by a literal `data: [DONE]` frame, which ends with a blank line and has no
  `event: done` field
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2612)).
- Each chunk is a `CreateChatCompletionStreamResponse` with
  `object: "chat.completion.chunk"`, same `id`/`created`/`model` on every chunk,
  and `choices[]` containing `index`, `delta` (incremental `role`, `content`,
  `refusal`, `tool_calls`, `function_call`, `audio`), `logprobs`, `finish_reason`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L50587)).
- Example wire sequence (`data:` JSON chunks, then a final chunk with
  `delta: {}` and `finish_reason: "stop"`, then `data: [DONE]`)
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L3064)).
- SSE framing itself (WHATWG): `Content-Type: text/event-stream`, UTF-8,
  fields `name: value`, blank line dispatches, lines beginning with `:` are
  comments, `event:`/`data:`/`id:`/`retry:` are the standard fields, multiple
  `data:` lines join with LF, and an event without a trailing blank line at EOF
  is not dispatched
  ([SSE](https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation)).

### 1.3 `stream_options.include_usage`

- Only valid with `stream: true`. When `include_usage: true`, one extra chunk
  is streamed before `data: [DONE]`: its `usage` holds total token usage for
  the request and `choices` is always `[]`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L48681)).
- Other chunks then include `usage: null`; the usage field is omitted unless
  `include_usage` is set
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L50587)).
- If the stream is interrupted or cancelled the final usage chunk may not be
  received (same source).
- `stream_options.include_obfuscation` (default true) adds a random `obfuscation`
  string to delta events to normalize payload size; set `false` to opt out
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L48681)).

### 1.4 `POST /v1/embeddings`

**Request** `CreateEmbeddingRequest`: required `model` and `input` (`string`,
array of strings, array of integers, or array of token arrays; 1–2048 inputs),
plus `encoding_format` (`float` default, or `base64`), `dimensions`, `user`.
Response `CreateEmbeddingResponse`: `object: "list"`, `model`, `data[]`
(`index`, `embedding` — float array or base64 string, `object: "embedding"`),
`usage{prompt_tokens, total_tokens}`
([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L51213),
[OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L51306)).

### 1.5 `/v1/models`

- `GET /models` → `ListModelsResponse`: `object: "list"`, `data[]` of `Model`
  (`id`, `object: "model"`, `created`, `owned_by`, optional `shutdown_date`),
  plus pagination fields `first_id`, `last_id`, `has_more` (present only when
  pagination is enabled). Query parameters `limit` (default 10,000, max 10,000),
  `order` (`desc` default), `after`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L10651)).
- `GET /models/{model}` → a `Model`; 404 `ErrorResponse` if not found
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L10781)).

---

## 2. Authentication and request IDs

### 2.1 Auth header

- HTTP Bearer: `Authorization: Bearer OPENAI_API_KEY_OR_ACCESS_TOKEN`; spec
  `securitySchemes.ApiKeyAuth` is `type: http, scheme: bearer`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L135692),
  [Auth docs](https://developers.openai.com/api/docs/api-reference/authentication)).
- Optional scoping headers `OpenAI-Organization: $ORGANIZATION_ID` and
  `OpenAI-Project: $PROJECT_ID`
  ([Auth docs](https://developers.openai.com/api/docs/api-reference/authentication)).
- `Content-Type: application/json` on JSON endpoints (all examples in
  [OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2706)).

### 2.2 Request IDs

- `x-request-id` response header: server-generated unique identifier per
  request, recommended for logging/troubleshooting; the official Python SDK
  exposes it as `response.request_id` and `APIStatusError.request_id` by
  reading `response.headers.get("x-request-id")`
  ([Overview](https://developers.openai.com/api/reference/overview/),
  [SDK-PY `_response.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_response.py),
  [SDK-PY `_exceptions.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_exceptions.py)).
- Optional client-supplied `X-Client-Request-Id` request header: caller-controlled
  format (e.g. UUID or internal trace ID), ASCII only, ≤ 512 chars, must be
  unique per request — otherwise the request fails with 400. Not added
  automatically. Logged for supported endpoints including chat/completions and
  embeddings
  ([Overview](https://developers.openai.com/api/reference/overview/),
  [Auth docs](https://developers.openai.com/api/docs/api-reference/authentication)).
- Note: the OpenAPI spec defines no response header schema for `x-request-id`
  or `x-ratelimit-*` on `/chat/completions`; it only shows `x-request-id` in a
  curl example
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L9772)).
  The header convention is thus de-facto (docs + SDK), not spec-enforced.
- Generated `id` fields (e.g. `chatcmpl-...`, `req_...` in list responses) are
  opaque object IDs and distinct from `x-request-id`.

---

## 3. Error response envelope, status codes, error types

### 3.1 Envelope

```json
{
  "error": {
    "message": "...",
    "type": "invalid_request_error",
    "param": null,
    "code": "model_not_found"
  }
}
```

- Schema `ErrorResponse` requires `error`; `Error` requires `type`, `message`,
  `param`, `code` (nullable strings), with optional `misalignment` details
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L55716)).
- Semantics per error-codes guide: `message` human-readable; `type` broad
  category; `param` offending field or null; `code` specific cause (e.g.
  `credit_balance_exhausted`, `model_not_found`, `server_is_overloaded`)
  ([Error codes](https://developers.openai.com/api/docs/guides/error-codes)).
- Observed `type` values include `invalid_request_error`, `rate_limit_error`,
  `server_error`, `service_unavailable_error`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L135626)).
- Some 401/403 responses may be `text/plain` whose body is JSON-encoded error
  text containing an error object and HTTP status
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2667)) —
  an oddity; design our `/v1` to always return `application/json` `ErrorResponse`.

### 3.2 Status codes and error types

| Status | Type / codes | Meaning |
|---|---|---|
| 400 | `invalid_request_error` (`model_not_found`, `context_length_exceeded`, `unsupported_parameter`, `invalid_json_schema`, `invalid_prompt`, etc.) | Bad request; fix cause before retrying |
| 401 | `authentication_error`-class | Invalid auth (revoked key, wrong org/project, IP not authorized) |
| 403 | permission / region | Unsupported country/region, policy violation (`misalignment_policy_violation`) |
| 404 | `not_found_error` / `model_not_found` | Resource or model unavailable |
| 409 | `ConflictError` | Concurrent modification (SDK mapping) |
| 422 | `UnprocessableEntityError` | Well-formed but unprocessable |
| 429 | `rate_limit_error` (`rate_limit_exceeded`, `slow_down`, `flex_unavailable`, billing/spend codes) | Rate limit, or billing/quota — check `error.code` |
| 500 | `server_error` | Internal error; retry with brief wait |
| 503 | `service_unavailable_error` (`server_is_overloaded`) | Model overloaded; retry if safe |

Sources:
[Error codes](https://developers.openai.com/api/docs/guides/error-codes),
[Rate limits](https://developers.openai.com/api/docs/guides/rate-limits),
[OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2640),
[SDK-PY `_exceptions.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_exceptions.py).

---

## 4. Rate-limit headers and `Retry-After`

- OpenAI exposes `x-ratelimit-limit-requests`, `x-ratelimit-remaining-requests`,
  `x-ratelimit-reset-requests`, `x-ratelimit-limit-tokens`,
  `x-ratelimit-remaining-tokens`, `x-ratelimit-reset-tokens`, and project-scoped
  `x-ratelimit-*-project-tokens`. Reset headers describe window reset, not when
  to schedule retries
  ([Rate limits](https://developers.openai.com/api/docs/guides/rate-limits)).
- Retry guidance: check `x-should-retry: false` (stop), then prefer
  `retry-after-ms`, then `Retry-After`, else exponential backoff with jitter
  ([Rate limits](https://developers.openai.com/api/docs/guides/rate-limits)).
- `Retry-After` on OpenAI 429/503 responses is `integer` seconds ≥ 1, may be
  omitted when no delay is computed
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L135626)).
- Official Python SDK default retries: `max_retries=2`, initial delay `0.5s`,
  max delay `8.0s`; retries on status 408, 409, 429 and >= 500 unless
  `x-should-retry` overrides; reads `retry-after-ms` then `retry-after`
  ([SDK-PY `_constants.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_constants.py),
  [SDK-PY `_base_client.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_base_client.py)).
- Standards: RFC 6585 defines 429 and says a `Retry-After` header MAY be
  included. RFC 9110 defines `Retry-After = HTTP-date / delay-seconds` (non-negative
  integer seconds)
  ([RFC 6585 §4](https://www.rfc-editor.org/rfc/rfc6585#section-4),
  [RFC 9110 §10.2.3](https://www.rfc-editor.org/rfc/rfc9110#section-10.2.3)).
- `x-ratelimit-*` names are a de-facto OpenAI convention, not IETF standard.
  The IETF draft (`draft-ietf-httpapi-ratelimit-headers-12`, not yet an RFC)
  proposes structured fields `RateLimit`, `RateLimit-Policy`, and
  `RateLimit-Partition`
  ([RateLimit draft](https://datatracker.ietf.org/doc/html/draft-ietf-httpapi-ratelimit-headers)).
- Image endpoints also document `X-RateLimit-Limit-Images`,
  `X-RateLimit-Remaining-Images`, `X-RateLimit-Reset-Images`
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L10183)).

---

## 5. Error behavior mid-stream

- After HTTP 200 and streaming start, a failure may be delivered as a data frame
  containing a JSON object with an `error` field instead of a completion chunk.
  The stream schema models only successful chunks; an interrupted stream may
  end without the `data: [DONE]` marker
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L2638)).
- Official Python SDK behavior (`legacy` stream mode used by Chat Completions):
  on a parsed JSON frame with an `error` key it raises `APIError` with
  `message`, `body=data["error"]`, and `request`; it stops at any `data:` frame
  starting with `[DONE]` (prefix match, not equality)
  ([SDK-PY `_streaming.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_streaming.py)).
- The SDK's SSE decoder skips comment lines (`:`), strips one leading space after
  `:`, joins multi-line `data:` with LF, and dispatches on a blank line — matching
  WHATWG SSE
  ([SDK-PY `_streaming.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_streaming.py),
  [SSE](https://html.spec.whatwg.org/multipage/server-sent-events.html#event-stream-interpretation)).
- Responses API uses a different event model (`response.completed`,
  `response.failed`, `response.incomplete`, `error` typed events); this is not
  the Chat Completions contract
  ([Streaming guide](https://developers.openai.com/api/docs/guides/streaming-responses)).

**Implication for our `/v1`:** emit mid-stream errors as
`data: {"error": {"message": ..., "type": ..., "param": null, "code": ...}}`
followed by stream termination (and should still try to send `data: [DONE]`?
Official spec says an interrupted stream may omit it; safest is error frame
then close connection without `[DONE]`, matching OpenAI examples).

---

## 6. Extension points suitable for platform customization

OpenAI-compatible clients are tolerant of extra fields:

- **Unknown response fields are ignored/allowed**: the official Python SDK's
  Pydantic models set `ConfigDict(extra="allow")`, so additive fields on chunk
  and response objects are safe for Python clients
  ([SDK-PY `_models.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_models.py)).
  Note: this is proven from the Python SDK; other SDKs/languages should be
  tested before relying on it. Keep additive fields optional and non-breaking
  (never rename/remove standard fields).
- **Platform request ID**: add a response header like `X-Platform-Request-Id`
  (or similar) alongside the conventional `x-request-id`; honor incoming
  `X-Client-Request-Id` (ASCII, ≤512, else 400) for correlation. Echo both on
  errors. This follows the existing OpenAI convention rather than inventing
  new semantics
  ([Overview](https://developers.openai.com/api/reference/overview/)).
- **Platform error code**: keep the standard `error` envelope and standard
  `type` values; put platform-specific codes in `error.code` (string) so
  clients that branch on `code` still work; optionally add a namespaced
  `error.platform_code` or `error.metadata` only as an additive field. Avoid
  changing `type`/`message` semantics
  ([Error codes](https://developers.openai.com/api/docs/guides/error-codes)).
- **Rate limit headers**: emit `Retry-After`, `retry-after-ms`,
  `x-should-retry`, and OpenAI-style `x-ratelimit-*` headers; these are
  consumed by official SDKs
  ([Rate limits](https://developers.openai.com/api/docs/guides/rate-limits),
  [SDK-PY `_base_client.py`](https://github.com/openai/openai-python/blob/81c165b9793f72bc6d5f1d55ba318b2adde8a27f/src/openai/_base_client.py)).
- **Metadata/usage IDs**: `metadata` (16 string kv pairs) and `user` are
  standard request fields usable for tagging; response `usage` can carry extra
  detail fields additively
  ([OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L62348),
  [OAS](https://github.com/openai/openai-openapi/blob/80fd06ea638580c71d989b4b3e34b09613080dcd/openapi.yaml#L49151)).
- **Stream usage chunk**: `stream_options.include_usage` already provides a
  platform hook for billing/accounting usage; compute it server-side and send
  the final empty-choices chunk before `[DONE]`.
- **Do not** break: `object` constants (`chat.completion`,
  `chat.completion.chunk`, `list`, `model`, `embedding`), `data: [DONE]`
  sentinel, `choices[].index`/`delta`/`finish_reason`, HTTP status class
  mapping, `Authorization: Bearer` auth, and `ErrorResponse` envelope shape.

---

## 7. Open questions / judgement calls for the platform

1. Whether to mirror `X-Client-Request-Id` validation (400 on >512 chars or
   non-ASCII) — OpenAI does; low cost to match.
2. Whether to expose `x-ratelimit-*` per request or only a subset
   (`Retry-After` + `retry-after-ms` are the semantics SDKs actually use).
3. Whether mid-stream error should be followed by `[DONE]`; OpenAI says an
   interrupted stream may omit it, and its SDK raises on the error frame
   before reaching `[DONE]`, so omitting is compatible; emitting it after the
   error frame is friendlier to naive clients but not observed in OpenAI.
4. How to namespace platform-specific error codes vs. reusing OpenAI codes
   like `model_not_found`, `rate_limit_exceeded`, `context_length_exceeded`.
