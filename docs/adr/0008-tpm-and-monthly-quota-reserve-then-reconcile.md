# TPM 与月度额度采用「预占 + 事后校正」，并与 usage_events 对账

请求进入时按 `输入 token 估算 + min(max_completion_tokens, 模型默认输出上限)` 预占 TPM 与月度额度；请求结束（含流式/中断）拿到实际 usage 或 #5 的估算值后，按 `actual - reserved` 做差值校正（可为负）。月度计数每日以 `usage_events.total_tokens` 为准对账修正。

## Considered Options

- **只在结束时按实际 usage 扣减**：实现简单，但流式请求在生成期间不占额度，可被突发打满。未采用。
- **预占 = 整个模型上下文上限**：保守防超卖，但容易误伤（大量请求明明用不了那么多）。未采用。

## Consequences

- 被拒绝的请求（预占后超限）不产生 UsageEvent（#5），因为未调用上游。
- 预占值过大导致的误 429 是已知权衡；公式要写进文档，后续可按实际分布调参。
- 每个请求结束时都要执行一次校正；中断/估算路径与 `estimated` 口径一致（#5）。