# UsageEvent 只存 token 事实不存金额，成本按事件时间匹配价格版本计算

`usage_events` 不落金额、不落 `price_version_id`，只存 `model_id` / token 分项 / `event_time` / 租户标识；成本在查询与对账时按事件时间匹配 `ModelPrice` 生效区间计算。`ModelPrice` 不可变，改价 = 新增版本，定价错误更正是回填生效时间的新版本并记审计。不预留空的金额列；接入计费时另建 billing 表，以 UsageEvent 为事实源。

## Considered Options

- **入库时快照 `price_version_id` + 金额列**：查询无需 join、结果不可变，但价格修正需要调整单，且计量事实被定价绑死。未采用。
- **事件里存单价与金额明文**：每行放大且价格版本不可追溯。未采用。

## Consequences

- 任何时点的成本都能从 UsageEvent + ModelPrice 重算；价格修订只影响重算口径。
- 成本查询需要按 `(model_id, event_time)` 匹配价格区间；汇总表若以后要加金额列，只能作为查询物化而非事实。
- 计费模型（账单、调整单、结算）由未来票专门设计，不在此处预留列。
