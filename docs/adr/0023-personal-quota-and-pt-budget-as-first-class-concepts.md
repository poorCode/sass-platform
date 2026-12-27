# 个人额度与个人 Key 是一等概念：挂在 Membership 上的 pt 月度预算

组织内每个 **User**（经 **Membership**）有自己的 **Personal Quota**（月度 **pt** 额度，UTC 自然月硬限制）与至多一把 **Personal API Key**（归属本人，所有 active 角色可拥有，仅本人可查看/轮换）。个人额度由 **Owner/Admin** 在控制台设置，未设置时继承平台默认（200 pt，配置项）；提额走 **Quota Request**（成员提交 → Owner/Admin 审批，不能审批自己的）。**Personal Quota** 与管理入口进控制面 API，**Project Quota** 仍只由平台 `/ops` 修改。

**计量与计价**：个人调用的 **pt** 花费 = `ModelPrice` 列表成本（整数微单位 USD）× 该 **Model** 的 **pt 倍率**（`models` 上的非负微单位字段，默认 1.000000；`0` 即**不扣预算模型**，按模型显式配置，不按名称/provider 隐式匹配）。`UsageEvent` 仍不存金额（ADR-0006）；`usage` 消费者写入 `UsageEvent` 的同一事务按事件时间匹配价格版本、倍率取事件携带的请求时快照（`pt_multiplier_micro`，缺失时回退为写入时模型当前倍率，见 ADR-0024），把结果快照进 append-only 的 pt 账本（`pt_micro`、列表成本、倍率、价格版本）；倍率调整只影响之后开始的请求。

**网关**：个人 Key 在签发时绑定组织内最早创建的 active **Project**（存储 `project_id`），请求走完整既有管线（Project 的并发/RPM/TPM/月度额度）**再加**个人 pt 额度：判定顺序 并发 → RPM → TPM → Project 月度 → 个人 pt，在一个 Lua 内完成；个人额度消耗与 TPM/月度额度同一「预占 + 事后校正」口径（ADR-0008），预占 pt = `(输入估算 × 输入价 + min(max_completion_tokens, 模型输出上限) × 输出价) × 倍率`。**不扣预算模型**（倍率 0）预占 0 pt、跳过个人额度检查，额度耗尽时仍可调用（仍受限 Project 配额）。超限返回现有 429 `quota_exceeded`（`x-should-retry: false`，无 `Retry-After`），message 区分 Project 额度与个人额度；**不引入 402**，不改 `/v1` 契约的错误码表。

**可见性与生命周期**：Developer/Viewer 只见自己的 `/personal`； Owner/Admin 在 `/members` 见全部成员额度、本月已用 pt 与提额申请（任何角色都看不到他人的 API Key 明文）。个人 Key 的调用同时计入其绑定 Project 的用量与调用记录（不拆分口径）。Membership 被移除或 User 被停用后个人 Key 鉴权失败（不自动 `revoked`，恢复后可再用）；额度变更（直接设置或批准申请）即时生效、写 `audit_events`、失效该成员的个人额度缓存，降额度不中断进行中请求。

## Considered Options

- **每个用户自动建一个隐藏 Project，个人额度 = Project 的 quota**：网关/计量/限流零改动，但 Project 语义被污染（控制台、`/ops`、审计、统计都会出现幽灵项目），之后拆不开。未采用。
- **个人 Key 自带一套独立限流（不受 Project 配额约束）**：要把限流器从「按 Project」扩成两种作用域，且缺省速率值无人定义。未采用。
- **照搬参考实现：超限返回 402、按模型族（deepseek/glm 前缀）隐式免费、历史花费随倍率实时重算**：改已发布 `/v1` 错误契约；隐式前缀规则会让新模型意外免费；实时重算让历史对账漂移。未采用。
- **消费者写入时读取模型当前倍率（而非请求时快照）**：迟到/重放/延迟消费的事件在倍率调整后会写入新倍率，与网关当时按请求时快照预占/校正的个人计数不一致，违反「倍率调整不追溯历史」。未采用。
- **查询时按带生效区间的倍率版本重算 pt**：与 ADR-0006 的成本重算口径一致，但个人额度的预算消耗需要稳定可对账，事件时快照更合适；列表成本仍可按 ADR-0006 重算。未采用。

## Consequences

- 新增概念：**Personal API Key**、**Personal Quota**、**Quota Request**、**pt**、**pt 倍率**、**不扣预算模型**（见 `GLOSSARY.md`）；`docs/data/quota-and-rate-limit.md` §1「v1 不做 Key 级限流/配额」对个人额度作例外说明，§7「仅平台内部修改配额」仅对 Project Quota 保留。
- 个人 Key 鉴权需要知道「这把 Key 属于谁」：网关鉴权缓存条目与鉴权查询扩展到个人 Key；`usage_events`/`call_records`/`usage_aggregates` 增加个人调用归属维度（`user_id` 可空），否则个人用量无法按人汇总。
- 个人 pt 额度计数放 Redis（按月按成员），与 Project 月度计数一样每日以 pt 账本对账修正；Redis 不可用与既有维度同样 fail-open。
- 控制台新增 `/personal`「个人额度」页（额度卡、KPI、今日/区间图表、按模型细分、API Key 卡片、额度规则、提额申请）与 `/models`「模型价格」页；`/members` 扩展「个人额度」列与提额审批区；`/ops/models/[id]` 增加 pt 倍率维护（写 ops 审计）。
- 个人额度页图表数据需要新的按成员聚合与查询端点；Project/Key 维度的既有用量查询不改。
- 个人 Key 绑定的 Project 归档后该 Key 调用 403 `project_archived`；轮换/重置时重新绑定当前最早的 active Project。
