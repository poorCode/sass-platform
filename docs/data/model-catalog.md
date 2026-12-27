# 模型目录与定价

#6「模型目录与定价配置」的产出。上游依赖：#2 领域模型（Model / ModelPrice 概念）、#4（`max_output_tokens` 是预占公式输入）、#5（成本按事件时间匹配价格版本，ADR-0006）、#7 `/v1` 契约（`GET /v1/models` 的 `id`/`created`/`owned_by`）。

## 1. 模型条目（`models`）

| 字段 | 说明 |
|---|---|
| `id` | `mdl_` + ULID，内部主键 |
| `model_name` | 对外模型名（如 `gpt-x`），**全局唯一且不可变**；即 `/v1/models` 的 `id` 与请求里的 `model` |
| `provider` | `owned_by` 的来源（如 `openai`、`anthropic`、`internal`） |
| `router_model_id` | Router 侧标识，仅内部使用，不对外暴露 |
| `modalities` | 模态/能力数组（如 `text`、`embeddings`、`image`） |
| `context_window` | 上下文窗口（tokens） |
| `max_output_tokens` | 模型默认输出上限（tokens），供 #4 预占公式使用 |
| `status` | `active` / `disabled` / `deprecated` / `retired`（见 §5） |
| `pt_multiplier_micro` | **pt 倍率**：非负整数微单位（`1_000_000` = `1.000000` = 原价，默认；`0` = **不扣预算模型**，费用由公司承担、不计入 **Personal Quota**；`CHECK >= 0`）；迁移 `000009` 为既有行补默认值 `1000000` |
| `created_at` / `updated_at` | 时间戳；`/v1/models` 的 `created` = `created_at` 的 Unix 秒 |

- `model_name` 不可变：它是外部契约的一部分（#7 承诺 `/v1/models` 的 `id`），改名会破坏兼容；需要新名字 = 新条目。
- 存储：PostgreSQL（与业务库同库，遵循 ADR-0001 的租户/命名约定；模型目录是平台级全局数据，不带 `org_id`）。

## 2. 定价（`model_prices`）

| 字段 | 说明 |
|---|---|
| `id` | `mpx_` + ULID |
| `model_id` | 所属 **Model** |
| `input_price` | 输入 token 单价 |
| `output_price` | 输出 token 单价 |
| `cache_read_price` | 缓存读取 token 单价，可选（0/null 表示未区分） |
| `cache_write_price` | 缓存写入 token 单价，可选（v1 无对应计量分项时留空） |
| `reasoning_price` | 推理 token 单价，可选（v1 无对应计量分项时留空） |
| `effective_from` | 生效起点（含），timestamptz，UTC |
| `effective_to` | 生效终点（不含），null 表示至今 |

- **单位**：每 **1M token**；金额为**整数微单位**（$1 = 1,000,000 微单位，6 位小数精度）——与 #5 的「金额用整数微单位」一致，避免浮点。
- **不可变 + 半开区间** `[effective_from, effective_to)`：同一模型的价格区间不重叠；改价 = 新增一行（`effective_from` 可为未来时间，此时旧行 `effective_to` 设为同一时刻）；定价错误更正是新增一个回填 `effective_from` 的版本并写审计。
- **v1 计价范围**：只对 `input_price` / `output_price` / `cache_read_price` 计价；`cache_write_price` / `reasoning_price` 字段先存在但 v1 留空（待计量事件出现对应分项再启用；控制台「模型价格」页与 `GET /models` 只展示输入/输出/缓存读分项，缓存写仅在 ops 模型价格维护中保留）。
- 成本计算见 `docs/data/metering-model.md` §6（按 **UsageEvent** 事件时间匹配价格版本）。
- **pt 折后价（共享纯函数 `backend/internal/ptcalc`）**：给定价格版本分项与 `pt_multiplier_micro`，折后 pt 单价 = `价格 × 倍率 / 1_000_000`（整数、half-up、溢出饱和为 `MaxInt64`，负值按 0 处理）；可选分项为 null 时保持 null；倍率 0 时折后价为 0。一次调用的 pt 花费在事件发生时按该规则快照（见 ADR-0023、`docs/data/metering-model.md`）。

## 3. 维护方式：最小内部运维页面（v1 范围）

v1 提供一个**最小内部运维页面**（运维后台，仅平台内部人员可用，与租户控制台账号体系隔离）：

- **范围**：模型目录的列表、新建、编辑（`model_name` 创建后不可改；可改 `provider`、`router_model_id`、`modalities`、`context_window`、`max_output_tokens`、`pt_multiplier_micro`）；**状态切换**（`active` / `disabled` / `deprecated` / `retired`）；**价格版本新增**（选择模型，填 `effective_from` 与各分项单价，只能新增、不能修改已有版本）。
- **pt 倍率维护**：新建模型时可填初始 `pt_multiplier_micro`（默认 `1000000`）；详情页以 6 位小数显示（如 `1.000000`，`0` 显示为「不扣预算」）并可编辑（带 `version` 乐观锁，陈旧 409 `conflict`）；写入同事务写 `ops_audit_events`（`before`/`after` 含 `pt_multiplier_micro`），提交后 `INCR catalog:version`，网关 1 秒内刷新快照；倍率调整只影响之后的事件，历史 pt 花费不变。
- **不做**：批量导入导出、细粒度权限（单一 `ops_admin` 角色即可）、审计查询 UI（审计事件写库，查询用 SQL/后续再做）。
- **账号**：平台员工账号，独立于租户 **User**；所有写操作要求 `ops_admin`。
- **审计**：所有变更写审计事件（actor=平台员工账号、动作、目标 model id / price id、前值/后值、时间）。
- 初始目录可用一次性种子文件（如 `configs/models.yaml`）导入，日常维护走该页面。
- 页面位置与内部 API 已由 #19 定稿：`web/` 的 `(ops)` 路由组 `/ops/*`，由独立部署单元 `ops-api` 提供 `/ops/api`（见 `docs/architecture/ops-console.md`、ADR-0020）；账号由 `opsctl` 管理。

## 4. 对外展示

- `GET /v1/models` 与 `GET /v1/models/{id}` 列出 **`active` 与 `deprecated`** 的模型（两者都可调用）；`disabled` 与 `retired` 不列出，调用返回 404 `model_not_found`。
- 字段映射：`id` = `model_name`、`object: "model"`、`created` = `created_at` Unix 秒、`owned_by` = `provider`；分页沿用 #7（`after` / `limit` / `order` 与 `first_id`/`last_id`/`has_more`）。
- `deprecated` 模型在目录文档里标注弃用日期；控制台「模型价格」页（`/models`）展示全部可调用模型：KPI（可用模型数、不扣预算模型数、最高/最低输入价及对应模型）、搜索/预算筛选（全部 / 不扣预算 / 扣预算）/排序（按价格 / 按名称）、模型卡片（原价 USD 分项与折后 pt 分项并列、不扣预算标记、上下文、最大输出、模态）；接入文档页展示当前生效价格（每 1M token 单价与计费单位）。均不展示内部字段（`router_model_id`）与「协议」徽章。
- 目录变更（新增/弃用/下架/价格变更/倍率变更）写入文档 changelog。

## 5. 模型生命周期状态机

```
active ↔ disabled
active → deprecated → active (恢复) 或 → retired (终态)
```

| 状态 | 可调用 | `/v1/models` 列出 | 说明 |
|---|---|---|---|
| `active` | 是 | 是 | 正常 |
| `disabled` | 否（404 `model_not_found`） | 否 | 平台临时停用（故障/临时下线），不公告，可恢复 |
| `deprecated` | 是 | 是（目录文档标注弃用日期） | 产品弃用中，提前公告，可退回 `active` |
| `retired` | 否（404 `model_not_found`） | 否 | 永久下架，终态 |

- 状态切换只能通过运维页面（`ops_admin`）。
- **弃用通知**：`active → deprecated` 或直接退役前在文档 changelog 公告 + 控制台提示；**`retired` 前至少提前 30 天**公告（从 `deprecated` 起算），具体窗口由运营按模型确定。
- 模型弃用/下架是独立于 `/v1` 契约弃用的流程（#7 的 6 个月窗口针对契约破坏性变更）。

## 6. 目录、价格与 Router 能力不一致

- **平台目录是对外承诺的唯一来源**：是否可调用、对外名称、上下文窗口、`max_output_tokens`、价格都以平台目录为准。
- **Router 是实际能力的来源**：两者不一致时对外按平台目录返回（例如 Router 拒绝请求，则按 #7 错误映射返回 `upstream_error` / `unsupported_parameter`），不把 Router 的状态直接当契约。
- **每日健康探测**：对每个 `active` 模型发一个最小探测请求（若 Router 提供模型列表接口则调之）核对存在性/可用性；不一致时告警并写运维日志，由人工决定改目录还是修 Router。**不在请求路径上实时探测**。

## 7. 悬挂点

- #10：每日探测与运维告警的实现位置；数据面路由时如何读取目录（缓存/刷新）。
- #11：开发者控制台模型/价格展示页；运维页面的 UI 与路由（`/ops`）细节 → 已由 #19 定稿（`docs/architecture/ops-console.md`）。
- #6 之外：`cache_write_price` / `reasoning_price` 何时启用（等计量事件出现对应 token 分项）。