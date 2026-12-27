# 模型开放平台

面向外部开发者的模型开放平台：客户在控制台自助管理组织、项目与 API Key，经 OpenAI-compatible 网关调用模型、查询用量并在失败时获得清晰反馈。

## Language

### 租户与身份

**Organization**（组织）:
租户与身份边界，也是成员、项目与计费的主体；成员凭 **Membership** 进入。全局唯一性只有 **Org ID**。
_Avoid_: 租户, 公司, 账户, Account, Tenant

**Org ID**:
**Organization** 的带前缀 ULID 标识（`org_...`），是其唯一对外标识；没有 slug。
_Avoid_: slug, 短名

**Project**（项目）:
**Organization** 下的资源、隔离与配额单元；**API Key**、**Quota**、**UsageEvent** 与 **CallRecord** 都归属它。名称在同 **Organization** 的活动项目内唯一，ID 创建后不可变，不可跨组织迁移。
_Avoid_: 应用, 工作空间, Workspace, App

**User**（用户）:
全局账号（邮箱 + 密码），**仅经 Invitation 创建**，通过 **Membership** 加入 0..N 个 **Organization**。
_Avoid_: 账号, Account

**Membership**（成员）:
**User** 与 **Organization** 的关联，携带该用户在组织内的唯一 **Role**。
_Avoid_: 成员关系, 授权

**Role**（角色）:
组织级 RBAC 角色：**Owner**、**Admin**、**Developer**、**Viewer**；项目级权限 v1 不做。
_Avoid_: 权限组, 岗位

**Invitation**（邀请）:
**Organization** 授予某个邮箱加入的凭据（一次性、默认 7 天过期、可撤销）；**User** 接受后产生 **Membership**。平台内部开通 **Organization** 时向首任 Owner 发出邀请；控制台不提供注册与创建组织入口。
_Avoid_: 邀请码, 申请

**Session**（会话）:
**User** 在控制台登录后的有效凭据，绑定当前 **Organization** 上下文（`current_org_id`）；空闲 2 小时或绝对 12 小时后失效，可被即时撤销。
_Avoid_: 登录态, token

**API Key**:
**Project** 下的调用凭据，格式为 `sk-` 加 43 位 base62 的不透明密钥；平台只存 SHA-256 哈希与末 4 位，明文仅在创建或轮换时展示一次。状态 `active` ↔ `disabled`，`revoked` 为终态；可选 `expires_at`（最长 1 年）。无 Key 级作用域，每个 **Project** 最多 20 个非吊销 Key。
_Avoid_: Token, Secret, 密钥

**Key Rotation**（轮换）:
对 **API Key** 的原子操作：创建新 Key（返回明文）并立即吊销旧 Key，无宽限期。
_Avoid_: 刷新, 重生成

**Personal API Key**（个人 API Key）:
归属 **Membership**（**Organization** 内的 **User**）的调用凭据，每个成员至多一把，格式与哈希存储同 **API Key**；仅能由本人查看与重置（**Key Rotation**），任何 active 成员（含 **Viewer**）均可拥有。不归属 **Project**，其调用落在绑定的 **Project** 上，并同时受该 **Project** 的 **Quota** 与本人的 **Personal Quota** 约束；**Membership** 被移除或 **User** 被停用后鉴权失败（不自动 `revoked`）。
_Avoid_: 个人密钥, 用户 Token

### 模型目录与定价

**Model**（模型）:
平台目录中的可调用模型条目：对外模型名（如 `gpt-x`，全局唯一且不可变，作为业务标识与 `/v1/models` 的 `id`）、Provider、Router 侧标识、模态、上下文窗口、默认输出上限与状态；**平台目录是对外承诺的唯一来源**，Router 能力每日探测对齐，不一致时对外以目录为准。
_Avoid_: 模型配置, 模型信息

**ModelPrice**（模型价格）:
**Model** 下带生效区间 `[effective_from, effective_to)` 的不可变版本价格，按输入/输出/缓存 token 分项、每 1M token 以整数微单位计价；**UsageEvent** 按其事件时间匹配价格版本。
_Avoid_: 费率, 定价表

**pt**（积分）:
预算与花费的计量单位：1 pt = 1 USD 的整数微单位精度。一次调用的 pt 花费 = 按 **ModelPrice** 算出的 USD 列表成本 × 该 **Model** 的 **pt 倍率**，在事件发生时定格（倍率调整不追溯历史）；当月累计后用于 **Personal Quota** 判定。
_Avoid_: 点数, 积分余额, 代币

**pt 倍率**（Multiplier）:
**Model** 的非负目录属性（默认 1），表示该模型相对列表价的折扣系数；`0` 即 **不扣预算模型**（费用由公司承担，不计入 **Personal Quota** 消耗）。
_Avoid_: 折扣率, 系数

**不扣预算模型**:
**pt 倍率** 为 0 的 **Model**，其调用不扣个人预算；按 **Model** 显式配置，不按名称/provider 前缀隐式匹配。
_Avoid_: 免费模型, 公费模型

### 配额与计量

**Quota**（配额）:
挂在 **Project** 上的硬限制集合：RPM、TPM、并发数、月度 token 额度；未设置时取平台默认值。Redis 中的计数只是执行态派生数据，不是事实源。
_Avoid_: 限额, Limit

**Personal Quota**（个人额度）:
挂在 **Membership** 上的个人月度 **pt** 额度，由 **Owner/Admin** 设置、可被覆盖，未设置时继承平台默认个人额度；周期为 **Quota Period**，硬限制，耗尽即拒绝后续调用（**不扣预算模型**不受限）。`0` 表示禁止调用。
_Avoid_: 用户配额, 个人限额, 预算

**Quota Request**（提额申请）:
**User** 在 **Personal Quota** 耗尽或需要更多额度时提交的申请（期望额度 + 理由）；由同 **Organization** 的 **Owner/Admin** 审批（不能审批自己的申请），批准后把该成员的 **Personal Quota** 设为申请额度，拒绝则保留原额度；待审批期间可取消，每位成员同时至多一条 `pending`。
_Avoid_: 申请工单, 提额单

**RPM / TPM**:
每分钟请求数 / 每分钟 token 数的滑动窗口限制；并发数为同时进行中的请求数上限。
_Avoid_: QPS, 速率

**Quota Period**（月度周期）:
全局统一按 UTC 自然月（每月 1 日 00:00 UTC 重置）；展示层可再换算为本地时间。
_Avoid_: 账单月, 计费周期

**UsageEvent**（用量事件）:
一次请求的计量事实：以 **Request ID** 幂等，含 **Organization** / **Project** / **API Key**（或 **Personal API Key**）/ **Model**、输入/输出/缓存 token 数、`status`（`success` / `interrupted`）、**Estimated** 标记与上游原始 usage；平台侧拒绝与首 token 前失败不产生，append-only，保留 24 个月。
_Avoid_: 用量明细, 用量日志

**UsageAggregate**（用量汇总）:
由 **UsageEvent** 聚合出的小时级与天级汇总，维度为 **Project** / **API Key** / **Model**，append-only，保留 24 个月。
_Avoid_: 统计表, 报表

**CallRecord**（调用记录）:
一次对外 API 调用（含失败）的排障记录：request id、状态码、错误码、耗时、上下游错误、是否计量与 token 快照；与 **UsageEvent** 用 request id 互相定位，append-only，保留 90 天。
_Avoid_: 请求日志, 审计日志

**Estimated**（估算标记）:
上游未返回 usage 时由平台估算 token 并在 **UsageEvent** 上打的标记。
_Avoid_: 近似值, 预估

**Request ID**:
平台为每次对外 API 调用生成的追踪标识（`req_` + ULID）；所有响应头以 `x-request-id` 返回，是 **CallRecord** 与 **UsageEvent** 的关联键；客户端可传 `X-Client-Request-Id` 请求头做关联，平台原样回显。
_Avoid_: trace id, 请求号

### 平台组件

**Gateway**（数据面网关）:
对外 `/v1` 的唯一入口：校验 **API Key**、执行 **Quota**、把请求转发给 **Router**，并把每次调用写成 **CallRecord** 与 **UsageEvent**。
_Avoid_: 接入层, 代理层

**Router**（路由/推理接入服务）:
平台外部的上游服务（由 Router 团队提供），以 OpenAI-compatible 协议承接模型调用并实际路由到推理后端；平台目录是对外承诺，Router 是实际能力来源。
_Avoid_: 模型网关, 推理网关

## Relationships

- **Organization** 1—N **Project** 1—N **API Key**；**User** 0..N **Organization**（经 **Membership**，每组织一个 **Role**）
- **Membership** 1—0..1 **Personal API Key**、1—1 **Personal Quota**（未设置时继承默认值）、1—N **Quota Request**
- **Project** 1—1 **Quota**；**Project** *—N **UsageEvent** / **CallRecord** / **UsageAggregate**
- **Model** 1—N **ModelPrice**（按生效区间）、1—1 **pt 倍率**；**UsageEvent** 引用 **Model** 并按事件时间匹配价格版本

## Lifecycle

- **Organization**: `active` → `suspended`（禁止控制台登录与全部 API 调用，可恢复）→ `active`；`deleted`（终态）
- **Project**: `active` → `archived`（只读；其下 API Key 一律鉴权失败，可恢复）→ `active`；`deleted`（终态）
- **API Key**: `active` ↔ `disabled`；`revoked`（终态）；`expires_at` 到期后鉴权失败但不改状态字段
- **Personal API Key**: 同 **API Key** 的 `active` ↔ `disabled` / `revoked` 终态；每个 **Membership** 至多一把未吊销的
- **Quota Request**: `pending` → `approved`（更新 **Personal Quota**）或 `rejected`；`pending` → `cancelled`
- 删除均为软删（`deleted_at`），30 天后由清理任务硬删；**UsageEvent** / **UsageAggregate** / **CallRecord** 不随租户删除，只受保留期约束（90 天 / 24 个月）
