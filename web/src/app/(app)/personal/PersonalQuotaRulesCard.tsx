"use client";

import { TitledCard } from "@/components/ui";
import { resetScheduleText } from "@/lib/personalModel";
import type { PersonalQuotaResp } from "@/lib/consoleTypes";

/**
 * 额度规则 card on `/personal` (console-ia §5.9, ADR-0023): explains the
 * quota type (calendar-month hard limit), reset schedule (month start in the
 * console display timezone), over-quota behaviour (429 `quota_exceeded`, no
 * 402), billing unit (pt, model multiplier) and non-budget models (do not
 * consume the personal quota).
 */
export function PersonalQuotaRulesCard({ quota }: { quota: PersonalQuotaResp }) {
  const resetSchedule = resetScheduleText(quota.period_start);
  const rows: { term: string; description: string; testId: string }[] = [
    {
      term: "额度类型",
      description: "日历月硬控（UTC 自然月）",
      testId: "quota-rule-type",
    },
    {
      term: "重置时间",
      description: resetSchedule,
      testId: "quota-rule-reset",
    },
    {
      term: "超支行为",
      description: "请求返回 429 quota_exceeded",
      testId: "quota-rule-overage",
    },
    {
      term: "计费口径",
      description: "积分 pt，按模型倍率（1 pt = 1 USD 的微单位）",
      testId: "quota-rule-billing",
    },
    {
      term: "不扣预算模型",
      description: "不扣预算模型不占用你的额度，额度耗尽时仍可调用",
      testId: "quota-rule-non-budget",
    },
  ];
  return (
    <TitledCard title="额度规则" data-testid="personal-quota-rules-card">
      <dl className="flex flex-col gap-3">
        {rows.map((row) => (
          <div key={row.term} className="flex flex-col gap-0.5 sm:flex-row sm:gap-3">
            <dt className="w-28 shrink-0 text-sm font-medium text-muted">{row.term}</dt>
            <dd className="text-sm leading-6 text-foreground" data-testid={row.testId}>
              {row.description}
            </dd>
          </div>
        ))}
      </dl>
    </TitledCard>
  );
}
