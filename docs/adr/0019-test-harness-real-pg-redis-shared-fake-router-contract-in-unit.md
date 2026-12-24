# 集成测试用真实 PG/Redis 容器与共享假 Router；契约测试并入 Go 单元套件

集成层使用真实 PostgreSQL 与 Redis 容器（`backend/docker-compose.test.yml`，连接地址经 `TEST_DATABASE_URL` / `TEST_REDIS_ADDR` 注入），不用 miniredis / sqlmock 等替身；网关测试用共享的 `fakerouter` 包（Go 测试内 `httptest.Server`，E2E/负载用薄二进制 `cmd/fakerouter`）承担 Router 场景；`docs/api/*.md` 的样例以 golden fixture 形式并入 Go 单元套件，不引独立契约测试框架。

## Considered Options

- **替身（miniredis / sqlmock）**：快、无容器依赖，但测不出单 Lua 原子性（含 Redis `TIME`、ZSET 滑动窗口、60×1s slice）、复合外键、分区 `DROP`、`ON CONFLICT DO NOTHING`、Redis Streams consumer group / `XAUTOCLAIM`——这些都是设计依赖的真实语义。未采用。
- **testcontainers-go**：每包/每测试一个容器，隔离好但多一个 Go 依赖、启动慢，且与本地 `make test-integration` 的命令序列不一致。未采用。
- **独立契约测试框架 / VCR 录制回放**：契约样例已在 `docs/api/v1-contract.md` 与 `docs/api/console-api.md`，表驱动 + 字节级 fixture 足够；录制回放难覆盖超时/断流/错误映射且不可控。未采用。

## Consequences

- 本地与 CI 都需要 Docker（本机已具备 Docker 29.10.2 + Compose v5.8.1）；CI 的 `backend` 与 `web` 两个 job 各自用 Compose 起 PG/Redis。
- 依赖故障注入靠把依赖地址指向关闭端口、毒化实例或重启容器实现，无需生产代码留测试后门。
- 每个集成测试自建唯一租户、可并行（`t.Parallel()`）、不依赖执行顺序；migration 每套件跑一次。
- 假 Router 必须记录收到的请求（供断言 `include_usage` 强制注入、`model` 替换、内部凭据、`x-request-id`/`traceparent`）并覆盖错误/超时/断流场景；其场景代码是网关测试的单一来源。
- 契约变更必须先改 fixture 与 `docs/api/*.md`，二者同步更新是合并前检查项（`docs/operations/testing-strategy.md` §5.4）。
