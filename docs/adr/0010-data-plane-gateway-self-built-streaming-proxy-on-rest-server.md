# 数据面网关在 go-zero `rest.Server` 上自建流式代理，路由显式注册

`gateway` 部署单元用 `rest.Server` + 自建流式代理 handler，不使用 go-zero `gateway` 包（HTTP 转发写死 `Content-Type: application/json`、`io.Copy` 不 Flush、3s 超时、无熔断/重试、静态路由），也不使用 `httputil.ReverseProxy`（需要完全控制字节流以解析/剥离 usage chunk、注入 error 帧与读取 `ttft_ms`）。`/v1` 路由逐条显式注册（`patRouter` 仅支持 `:param`）；请求体用 `http.MaxBytesReader` 限长读取，不经 `httpx.Parse`。

## Considered Options

- **`httputil.ReverseProxy` + `ModifyResponse`/自定义 `FlushInterval`**：少写代码，但 `ModifyResponse` 只能整体改写响应，流式逐帧剥离 usage chunk 与中途插入 error 帧需要包一层自定义 body writer，等于重新实现控制流。未采用。
- **go-zero `gateway` 包**：不能透传 SSE，且超时/无 Flush 不可接受。未采用。

## Consequences

- 流式代理、首字节/帧间/总超时、断连取消、上游错误映射都由网关自实现，需重点测试。
- 上游走 HTTP/1.1 + 每实例熔断器 + 连接池（见 `docs/architecture/data-plane-gateway.md` §3）；收到首字节后不重试。
- 新增 `/v1` 端点必须显式注册路由，并更新 `docs/api/v1-contract.md`。