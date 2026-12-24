# 工具链基线：Go 1.26.12、goctl/go-zero v1.11.0（覆盖 submodule 的 1.9.2 文档基线）

后端工具链以 **Go 1.26.12、goctl v1.11.0、go-zero v1.11.0** 为基线：`backend/` 各 Go module 的 `go.mod` 写 `go 1.25.0`（go-zero v1.11.0 要求的 Go 下限）并加 `toolchain go1.26.12` 把工具链固定在当前稳定版；`goctl` 与 `go-zero` 同版本，升级需作为显式任务提交并重跑 `goctl api validate`。本 ADR 覆盖 `.ai-context/go-zero/tools.md` 中 goctl/go-zero 1.9.2、Go 1.26.3 的文档基线——该文件来自固定 commit 的 submodule，不改其内容，本仓库约定以本 ADR 为准。

## Considered Options

- **维持 1.9.2 + Go 1.26.3**（submodule 文档基线）：与 `tools.md` 一致，但落后两个大版本，缺熔断器 data race 修复，OTel 默认 exporter 为 jaeger（本栈用 otlpgrpc，需额外配置）。未采用。
- **v1.10.3**（zero-skills 称 stable target）：要求 Go 1.24.0；比 v1.11.0 旧，且 data race 修复只在 v1.11.0。未采用。
- **只写 `go 1.25.0` 不固定 toolchain**：本机与 CI 可能解析到不同 Go 版本，不可复现。未采用。

## Consequences

- 1.9.2 → 1.11.0 的差异（调研 §0 与 §1.2 已记）：熔断器 data race 修复；OTel 默认 exporter jaeger → otlpgrpc（移除 jaeger）；`httpc` breaker 的 acceptable 变化；JWT 失败日志 body 截断至 4KB；`gateway` 包不再强写 JSON Content-Type 并转发 trace 头；Redis 新增 `XGroupSetID`。本设计不用 `gateway` 包、JWT、`httpc`，基于 `rest.Server` + `core/breaker` + OTel + Redis Streams，这些差异为中性或有利。
- `docs/research/go-zero-gateway-capabilities.md` 中按 v1.9.2 标注的源码行号仅作背景；实现以 v1.11.0 源码为准。
- `toolchain go1.26.12` 依赖默认 `GOTOOLCHAIN=auto`（或预装 Go 1.26.12）自动切换；CI 显式安装同一 Go 版本。
- 环境校验（2026-12-24）：本机 `go version go1.24.13 darwin/arm64`（`GOTOOLCHAIN=auto`，已验证 `go.mod` 的 `toolchain go1.26.12` 会解析并切换为 `go1.26.12`）；`goctl version 1.11.0 darwin/arm64`（Homebrew `/opt/homebrew/bin/goctl`，与 go-zero v1.11.0 同版本）。
- 关闭 #10「数据面网关架构与上下游故障处理」的 goctl/go-zero 版本悬挂点。
