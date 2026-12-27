"use client";

import { TitledCard } from "@/components/ui";
import { StatusChip } from "@/components/console";
import { personalQuotaDisplay } from "@/lib/personalModel";
import type { PersonalQuotaResp } from "@/lib/consoleTypes";

/**
 * 个人额度 card on `/personal` (console-ia §5.9, ADR-0023): effective quota
 * and this Quota Period's used pt, percentage / overspend copy, a progress
 * bar that turns danger when exhausted, the period bounds with the reset time
 * (Asia/Shanghai, matching the console's timestamp formatting), a status chip
 * (启用中 / 已用尽) and the source hint (平台默认 / 管理员设置).
 */
export function PersonalQuotaCard({ quota }: { quota: PersonalQuotaResp }) {
  const d = personalQuotaDisplay(quota);
  return (
    <TitledCard
      title="个人额度"
      data-testid="personal-quota-card"
      headerAction={
        <StatusChip
          label={d.statusLabel}
          tone={d.statusTone}
          data-testid="personal-quota-status"
        />
      }
    >
      <div className="flex flex-col gap-4">
        <div className="flex flex-col gap-1">
          <p
            data-testid="personal-quota-usage"
            className="text-2xl font-semibold leading-8 tracking-tight text-foreground"
          >
            {`已用 ${d.usedText} / ${d.monthlyText}`}
          </p>
          <p data-testid="personal-quota-percent" className="text-sm text-muted">
            {`已使用 ${d.percentText}`}
            {d.overText ? (
              <span data-testid="personal-quota-over" className="ml-1 font-medium text-danger">
                {d.overText}
              </span>
            ) : null}
          </p>
        </div>

        <div
          role="progressbar"
          aria-label="个人额度使用进度"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Math.round(d.progressPercent)}
          aria-valuetext={`${d.percentText}（${d.usedText} / ${d.monthlyText}）`}
          data-testid="personal-quota-progress"
          data-exhausted={d.exhausted ? "true" : "false"}
          className="h-2 w-full overflow-hidden rounded-full bg-default"
        >
          <div
            data-testid="personal-quota-progress-bar"
            className={`h-full rounded-full ${d.exhausted ? "bg-danger" : "bg-accent"}`}
            style={{ width: `${d.progressPercent}%` }}
          />
        </div>

        <dl className="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-muted">当前周期</dt>
            <dd className="text-sm text-foreground" data-testid="personal-quota-period">
              {d.periodText}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-muted">下次重置</dt>
            <dd className="text-sm text-foreground" data-testid="personal-quota-reset">
              {d.resetText}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-muted">来源</dt>
            <dd className="text-sm text-muted" data-testid="personal-quota-source">
              {d.sourceLabel}
            </dd>
          </div>
          <div className="flex flex-col gap-1">
            <dt className="text-xs font-medium text-muted">剩余额度</dt>
            <dd className="text-sm text-muted" data-testid="personal-quota-remaining">
              {d.remainingText}
            </dd>
          </div>
        </dl>
      </div>
    </TitledCard>
  );
}
