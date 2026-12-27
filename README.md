# 模型开放平台（sass-platform）

面向外部开发者的模型开放平台：客户在控制台自助管理组织、项目与 API Key，经
OpenAI-compatible 网关调用模型、查询用量并在失败时获得清晰反馈。

- **控制面**（`console-api` + `web`）：会话登录、组织/成员/邀请（RBAC）、项目与
  API Key 生命周期、配额、用量、调用记录、模型目录与审计。
- **数据面**（`gateway` + `usage`）：API Key 鉴权、模型目录校验、配额/限流、
  流式与非流式转发、计量事件入队与消费（Redis Streams → PostgreSQL）。
- **运维后台**（`ops-api` + `web` 的 `/ops` 路由）：独立身份与 Cookie，管理模型
  目录与价格、Organization、配额、用户等。

领域词汇见 [`GLOSSARY.md`](GLOSSARY.md)，架构决策见 [`docs/adr/`](docs/adr/)。

## 仓库结构

```
backend/                Go 单模块（go-zero v1.11.0，goctl v1.11.0，toolchain go1.26.12）
  console-api/          控制面 API（/console/api，端口 8081）
  ops-api/              内部运维 API（/ops/api，端口 8082）
  gateway/              数据面 /v1 网关（端口 8080）
  usage/                计量消费者 + 每日定时任务（端口 8083，无公网入口）
  cmd/
    migrate/            migrate / seed-catalog / partition 子命令
    opsctl/             运维 CLI（ops 管理员引导、canary 名单）
    errorcatalog/       错误码目录生成/校验
    fakerouter/         本地假上游 Router
  internal/             共享库（apperror、审计、计量、限流、可观测性等）
  migrations/           内嵌 SQL 迁移（22 张表，月度分区）
  docker-compose.test.yml  PostgreSQL 17 + Redis 7（测试/本地开发依赖）
web/                    Next.js 16 控制台 + BFF（/console/api、/ops/api 反代，端口 3000）
configs/models.yaml     初始模型目录种子
deploy/                 Helm chart、监控配置、SOPS 加密密钥
scripts/                CI 校验脚本、负载脚本
docs/                   规格文档（架构、API 契约、数据模型、运维、测试策略、ADR）
Makefile                统一命令入口
```

服务级说明见 [`backend/README.md`](backend/README.md)、
[`web/README.md`](web/README.md) 及各服务目录下的 `README.md`。

## 环境要求

| 工具 | 版本 | 说明 |
|---|---|---|
| Go | 1.26.12 | `go.mod` 已钉 `toolchain go1.26.12`，本机会自动下载 |
| Node.js / pnpm | Node 24 / pnpm 10.33.3 | 前端 |
| Docker + Docker Compose | 任意近期版本 | 本地 PG / Redis 容器 |
| goctl | v1.11.0 | 仅在重新生成 `.api` 契约代码或 `make lint` 时需要 |
| Helm | v4.3.3 | 仅 `make helm-lint` 与 `backend/deploy` 测试需要 |

首次检出后初始化 `.ai-context/*` 子模块：

```sh
make bootstrap
```

## 本地开发环境

本地为「混合模式」（见 `docs/operations/deployment.md` §1）：Docker Compose 只起
PostgreSQL + Redis，其余服务在本机运行。

最省事的方式（准备完数据库后，见第 2 步）：

```sh
make dev-up                    # dev Redis :16380 + 4 个 Go 服务 + web :3000（状态在 .dev/）
make dev-restart SVC=console-api   # 改完后端后重建并重启单个服务
make dev-down                  # 停止 dev-up 启动的进程（Compose 保持运行）
```

脚本在 `scripts/dev/`（`dev-up.sh` / `dev-down.sh` / `dev-restart.sh`）：把 Go 二进制
构建到 `.dev/bin`、日志写到 `.dev/logs/<service>.log`、pid 文件在 `.dev/`，并为每个
服务渲染独立的 `DevServer.Port`（16060–16063，避免默认 6060 冲突）。若端口
8080–8083 / 19000 / 3000 已被其他进程占用（例如之前手动启动的旧运行时），脚本会
直接报错退出，请先停掉占用者。下面第 3、4 步是手动逐个启动的等价做法。

### 端口一览

| 服务 | 地址 |
|---|---|
| 前端控制台（web） | http://localhost:3000 |
| 运维后台（web `/ops`） | http://localhost:3000/ops/login |
| console-api | http://127.0.0.1:8081（`/healthz`、`/readyz`） |
| ops-api | http://127.0.0.1:8082（`/healthz`、`/readyz`） |
| gateway | http://127.0.0.1:8080（`/v1/*`、`/healthz`、`/readyz`） |
| usage | http://127.0.0.1:8083（`/healthz`、`/readyz`） |
| PostgreSQL（Compose） | `127.0.0.1:15432`，用户/密码 `sass`/`sass` |
| Redis（Compose） | `127.0.0.1:16379` |

### 1. 启动 PostgreSQL + Redis

```sh
make compose-up
```

### 2. 准备开发数据库

最省事的方式是用测试专用 seed 子命令：它会自动建库、执行迁移、导入模型目录，
并写入一套可登录的演示数据（Organization、Owner、Project、API Key、Ops 管理员）：

```sh
cd backend
go run ./console-api seed \
  -database-url 'postgres://sass:sass@127.0.0.1:15432/sass_platform_dev?sslmode=disable' \
  -suffix dev \
  -site-origin http://localhost:3000 \
  -out /tmp/sass-platform-seed.json
```

也可以只做迁移 + 目录种子（无演示账号）：

```sh
cd backend
DATABASE_URL='postgres://sass:sass@127.0.0.1:15432/sass_platform_dev?sslmode=disable' \
  go run ./cmd/migrate migrate
DATABASE_URL='postgres://sass:sass@127.0.0.1:15432/sass_platform_dev?sslmode=disable' \
  go run ./cmd/migrate seed-catalog -f ../configs/models.yaml
```

seed 是开发/测试专用命令：`APP_ENV`/`ENV` 为 `production`/`prod` 时拒绝执行，
非本机 DSN 需显式 `SEED_ALLOW=1`。

使用 `-suffix dev` 时的默认演示账号（密码均为 `E2E-Correct-Horse-Battery-42`）：

| 用途 | 邮箱 |
|---|---|
| 控制台 Owner | `owner-dev@example.com` |
| 运维后台管理员 | `ops-admin-dev@example.com` |

seed 写出的 `/tmp/sass-platform-seed.json` 中包含演示 API Key 明文（`api_key.plaintext`）。

### 3. 启动后端服务

四个 Go 服务的 `etc/<service>.yaml` 通过 `${ENV}` 读取配置：

```sh
export DATABASE_URL='postgres://sass:sass@127.0.0.1:15432/sass_platform_dev?sslmode=disable'
export REDIS_ADDR='127.0.0.1:16379'
export SITE_ORIGIN='http://localhost:3000'
export SESSION_SECRET='dev-session-secret-change-me'
export OPS_SESSION_SECRET='dev-ops-session-secret-change-me'
export CONSOLE_BASE_URL='http://localhost:3000'
export RETIRE_NOTICE_DAYS=30
export X_PLATFORM_SERVICE_TOKEN='dev-service-token'
export ROUTER_ENDPOINTS='["http://127.0.0.1:19000"]'
export METERING_SPOOL_DIR='/tmp/sass-platform-spool'
export CANARY_MODE=false
export CANARY_PROJECTS='canary:projects'
export CANARY_GATEWAY_ENDPOINTS='[]'

cd backend
go run ./cmd/fakerouter -addr 127.0.0.1:19000 &        # 本地假上游 Router
go run ./console-api -f console-api/etc/console-api.yaml &
go run ./ops-api -f ops-api/etc/ops-api.yaml &
go run ./gateway -f gateway/etc/gateway.yaml &
go run ./usage -f usage/etc/usage.yaml &
```

本地开发注意事项：

- **Redis 隔离**：`backend/docker-compose.test.yml` 的 Redis 被集成测试与 E2E 共用，
  会残留大量 `metering:events` 消息与 `quota:month:*` 键。本地开发建议另起一个
  Redis（例如 `docker run -d --name sass-platform-dev-redis -p 127.0.0.1:16380:6379 redis:7-alpine`），
  并把 `REDIS_ADDR` 指向 `127.0.0.1:16380`，避免 `usage` 消费到测试残留数据。
- **DevServer 指标端口**：四个服务的 `etc/*.yaml` 默认 `DevServer.Port: 6060`。
  本机同时运行多个服务时只有第一个能绑定 6060（其余会在日志中报
  `address already in use`，不影响主端口）；需要指标时复制一份配置并改
  `DevServer.Port`。
- **fakerouter 默认端口** 是 `:8083`，与 `usage` 冲突；本地请显式指定
  `-addr 127.0.0.1:19000` 并让 `ROUTER_ENDPOINTS` 指向它。
- 控制台会话 Cookie 名为 `__Host-session`（带 `Secure`），请通过
  `http://localhost:3000` 访问（浏览器将 localhost 视为安全上下文）；不要用
  局域网 IP 的明文 HTTP 访问。

### 4. 启动前端

```sh
cd web
pnpm install --frozen-lockfile
pnpm dev
```

`next.config.ts` 默认将 `/console/api/*` 反代到 `http://127.0.0.1:8081`、
`/ops/api/*` 反代到 `http://127.0.0.1:8082`，本地无需额外环境变量；如需覆盖：

```sh
CONSOLE_API_URL=http://127.0.0.1:8081 OPS_API_URL=http://127.0.0.1:8082 pnpm dev
```

打开 <http://localhost:3000>，未登录会跳转到 `/login`，用 seed 的 Owner 账号
登录即可。运维后台在 <http://localhost:3000/ops/login>。

### 快速验证

```sh
# 健康检查（全部应返回 200）
curl -sS http://127.0.0.1:8081/readyz
curl -sS http://127.0.0.1:8082/readyz
curl -sS http://127.0.0.1:8080/readyz
curl -sS http://127.0.0.1:8083/readyz

# 数据面：使用 seed 输出的 api_key.plaintext
curl -sS http://127.0.0.1:8080/v1/models \
  -H "Authorization: Bearer sk-..."
curl -sS http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-..." -H 'Content-Type: application/json' \
  -d '{"model":"gpt-x","messages":[{"role":"user","content":"hi"}]}'
```

## 常用命令

在仓库根目录执行（详见 [`Makefile`](Makefile)）：

| 命令 | 作用 |
|---|---|
| `make compose-up` / `make compose-down` | 启动 / 停止并清理测试栈（PG + Redis） |
| `make migrate` | 对 Compose 栈（`sass_platform_test_v1`）执行迁移 |
| `make test` | 后端 `go test -race ./...`（需测试栈运行中） |
| `make test-integration` | 起测试栈 → 迁移 → 测试 → 清理 |
| `make coverage-gate` | 后端测试 + 关键包行覆盖率 ≥80% 门禁 |
| `make build` | 编译全部 Go 二进制 |
| `make lint` | gofmt + go vet + `goctl api validate` + web lint |
| `make test-web` | 前端 Vitest 单元测试 |
| `make test-web-e2e` | Playwright E2E（真实 console-api + ops-api + PG/Redis） |
| `make helm-lint` | 渲染并校验 staging/prod Helm chart |

前端单独命令（在 `web/` 下）：`pnpm dev`、`pnpm lint`、
`pnpm exec next typegen && pnpm typecheck`、`pnpm test`、`pnpm build`、
`pnpm test:e2e`。

## 文档索引

| 文档 | 内容 |
|---|---|
| [`GLOSSARY.md`](GLOSSARY.md) | 领域术语（Organization、Project、API Key、UsageEvent 等） |
| [`docs/api/v1-contract.md`](docs/api/v1-contract.md) | 数据面 `/v1` 契约 |
| [`docs/api/console-api.md`](docs/api/console-api.md) | 控制面 `/console/api` 契约 |
| [`docs/architecture/`](docs/architecture/) | 网关、控制台 IA、身份、运维后台设计 |
| [`docs/data/`](docs/data/) | 计量模型、模型目录、配额与限流 |
| [`docs/operations/`](docs/operations/) | 部署拓扑、可观测性、测试策略、Runbook |
| [`docs/adr/`](docs/adr/) | 架构决策记录（ADR-0001..0022） |
| [`docs/implementation-plan.md`](docs/implementation-plan.md) | IMP-01..IMP-19 实现切片与验收 |
| [`CODING_STANDARDS.md`](CODING_STANDARDS.md) | 评审约定（linter 未覆盖的部分） |
| `backend/<service>/API.md` | 各服务端点、错误码与示例 |
| [`deploy/helm/sass-platform/README.md`](deploy/helm/sass-platform/README.md) | Helm 部署 |
| [`deploy/secrets/README.md`](deploy/secrets/README.md) | SOPS + age 密钥管理 |

## 测试与 CI

GitHub Actions 两个必跑 job（`.github/workflows/backend.yml`、`web.yml`）：
`backend` 执行 `goctl api validate`、gofmt、go vet、`go build`、起 Compose 测试栈、
`go test -race ./...` 与覆盖率门禁（关键包清单见
[`scripts/ci/coverage-packages.txt`](scripts/ci/coverage-packages.txt)）；`web`
执行 lint、typecheck、Vitest、build 与 Playwright E2E。完整说明见
[`docs/operations/testing-strategy.md`](docs/operations/testing-strategy.md)。

## 部署

staging / prod 为 Kubernetes + Helm + Higress Gateway API + GHCR 镜像，发布流程见
[`docs/operations/deployment.md`](docs/operations/deployment.md) 与
[`deploy/helm/sass-platform/README.md`](deploy/helm/sass-platform/README.md)。
