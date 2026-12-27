import { describe, expect, it } from "vitest";
import {
  personalKeyLastUsedText,
  personalKeyMask,
  personalKeyStatusLabel,
  personalKeyStatusTone,
  personalKeyDisplay,
  shouldShowPersonalKeyEmptyState,
} from "./personalModel";
import type { PersonalAPIKeyItem } from "./consoleTypes";

const key: PersonalAPIKeyItem = {
  key_id: "pky_1",
  last4: "aB3d",
  masked: "sk-••••••••aB3d",
  status: "active",
  created_at: "2026-06-01T12:00:00Z",
  last_used_at: null,
  expires_at: null,
  project_id: "prj_1",
  project_name: "默认项目",
};

describe("personal API key presentation helpers (console-ia §5.9)", () => {
  it("masks the last 4 as sk-••••••••xxxx", () => {
    expect(personalKeyMask("aB3d")).toBe("sk-••••••••aB3d");
    expect(personalKeyMask("")).toBe("sk-••••••••");
  });

  it("maps personal key statuses to Chinese labels and tones", () => {
    expect(personalKeyStatusLabel("active")).toBe("启用中");
    expect(personalKeyStatusLabel("revoked")).toBe("已吊销");
    expect(personalKeyStatusTone("active")).toBe("success");
    expect(personalKeyStatusTone("revoked")).toBe("danger");
    expect(personalKeyStatusLabel("weird")).toBe("weird");
    expect(personalKeyStatusTone("weird")).toBe("default");
  });

  it("shows 尚未使用 when the key was never used, otherwise formatted time", () => {
    expect(personalKeyLastUsedText(null)).toBe("尚未使用");
    expect(personalKeyLastUsedText(undefined)).toBe("尚未使用");
    expect(personalKeyLastUsedText("2026-06-01T12:00:00Z", "UTC")).toBe("2026-06-01 12:00:00");
  });

  it("renders the masked value from the payload when present, else derives it from last4", () => {
    expect(personalKeyDisplay(key).masked).toBe("sk-••••••••aB3d");
    expect(personalKeyDisplay({ ...key, masked: "" }).masked).toBe("sk-••••••••aB3d");
  });

  it("shows the empty state only when there is no key, an active project exists and there is no error", () => {
    expect(shouldShowPersonalKeyEmptyState({ key: null, hasActiveProject: true, error: false })).toBe(true);
    // No active project shows the create-project hint instead of the create button.
    expect(shouldShowPersonalKeyEmptyState({ key: null, hasActiveProject: false, error: false })).toBe(false);
    expect(shouldShowPersonalKeyEmptyState({ key, hasActiveProject: true, error: false })).toBe(false);
    expect(shouldShowPersonalKeyEmptyState({ key: null, hasActiveProject: true, error: true })).toBe(false);
  });
});

import {
  formatResetAt,
  microToPtInput,
  parsePtInputToMicro,
  personalQuotaDisplay,
  resetScheduleText,
  resolvePersonalQuota,
} from "./personalModel";
import { canManagePersonalQuota } from "./consoleModel";
import type { PersonalQuotaResp } from "./consoleTypes";

const quota: PersonalQuotaResp = {
  monthly_pt_micro: 200_000_000,
  used_pt_micro: 42_500_000,
  remaining_pt_micro: 157_500_000,
  source: "default",
  default_monthly_pt_micro: 200_000_000,
  period_start: "2026-12-01T00:00:00Z",
  period_end: "2027-01-01T00:00:00Z",
  reset_at: "2027-01-01T00:00:00Z",
  exhausted: false,
  month: { requests: 5, total_tokens: 2300, pt_micro: 42_500_000, covered_models: 2 },
};

describe("personal quota presentation helpers (console-ia §5.9)", () => {
  it("derives the quota card display fields for an active quota", () => {
    const d = personalQuotaDisplay(quota);
    expect(d.usedText).toBe("42.50 pt");
    expect(d.monthlyText).toBe("200.00 pt");
    expect(d.remainingText).toBe("157.50 pt");
    expect(d.percent).toBeCloseTo(0.2125, 6);
    expect(d.percentText).toBe("21.3%");
    expect(d.progressPercent).toBe(21.25);
    expect(d.statusLabel).toBe("启用中");
    expect(d.statusTone).toBe("success");
    expect(d.exhausted).toBe(false);
    expect(d.overText).toBeNull();
    expect(d.sourceLabel).toBe("平台默认");
    expect(d.periodText).toBe("2026-12-01 08:00 → 2027-01-01 08:00");
    expect(d.resetText).toBe("2027-01-01 08:00 重置");
  });

  it("shows exhausted state and overspend text when used exceeds the quota", () => {
    const over: PersonalQuotaResp = {
      ...quota,
      monthly_pt_micro: 40_000_000,
      used_pt_micro: 42_500_000,
      remaining_pt_micro: -2_500_000,
      source: "set",
      exhausted: true,
    };
    const d = personalQuotaDisplay(over);
    expect(d.exhausted).toBe(true);
    expect(d.statusLabel).toBe("已用尽");
    expect(d.statusTone).toBe("danger");
    expect(d.progressPercent).toBe(100);
    expect(d.percentText).toBe("106.3%");
    expect(d.overText).toBe("已超支 2.50 pt");
    expect(d.remainingText).toBe("-2.50 pt");
    expect(d.sourceLabel).toBe("管理员设置");
  });

  it("treats an explicit 0 quota as exhausted and 100% progress", () => {
    const zero: PersonalQuotaResp = { ...quota, monthly_pt_micro: 0, used_pt_micro: 0, remaining_pt_micro: 0, source: "set", exhausted: true };
    const d = personalQuotaDisplay(zero);
    expect(d.exhausted).toBe(true);
    expect(d.statusLabel).toBe("已用尽");
    expect(d.progressPercent).toBe(100);
    expect(d.overText).toBeNull();
    expect(d.percentText).toBe("0.0%");
  });

  it("prefers exhausted from the payload and clamps progress to 0..100", () => {
    expect(personalQuotaDisplay({ ...quota, exhausted: true }).exhausted).toBe(true);
    expect(personalQuotaDisplay({ ...quota, used_pt_micro: -5 }).progressPercent).toBe(0);
  });

  it("resolves an effective quota row for the members table (default vs set, 0 quota)", () => {
    expect(resolvePersonalQuota(quota)).toEqual({
      monthlyText: "200.00 pt",
      usedText: "42.50 pt",
      sourceLabel: "平台默认",
      sourceSet: false,
      exhausted: false,
    });
    const set: PersonalQuotaResp = { ...quota, monthly_pt_micro: 0, source: "set", exhausted: true };
    expect(resolvePersonalQuota(set)).toEqual({
      monthlyText: "0.00 pt",
      usedText: "42.50 pt",
      sourceLabel: "已设置",
      sourceSet: true,
      exhausted: true,
    });
  });

  it("formats a reset timestamp in Asia/Shanghai to minute precision", () => {
    expect(formatResetAt("2027-01-01T00:00:00Z")).toBe("2027-01-01 08:00 重置");
    expect(formatResetAt("2026-06-01T00:00:00Z", "UTC")).toBe("2026-06-01 00:00 重置");
    expect(formatResetAt(null)).toBe("—");
  });

  it("formats the monthly reset schedule in the display timezone (每月 1 日 HH:MM)", () => {
    expect(resetScheduleText("2027-01-01T00:00:00Z")).toBe("每月 1 日 08:00（Asia/Shanghai）");
    expect(resetScheduleText("2026-06-01T00:00:00Z", "UTC")).toBe("每月 1 日 00:00（UTC）");
    expect(resetScheduleText(null)).toBe("—");
  });

  it("parses decimal pt input to micro-pt (up to 6 decimals, >= 0)", () => {
    expect(parsePtInputToMicro("200")).toEqual({ micro: 200_000_000 });
    expect(parsePtInputToMicro(" 200.00 ")).toEqual({ micro: 200_000_000 });
    expect(parsePtInputToMicro("0.375")).toEqual({ micro: 375_000 });
    expect(parsePtInputToMicro("0")).toEqual({ micro: 0 });
    expect(parsePtInputToMicro("1.234567")).toEqual({ micro: 1_234_567 });
    expect(parsePtInputToMicro("")).toEqual({ error: "请输入月额度" });
    expect(parsePtInputToMicro({ toString: () => "" } as unknown as string)).toEqual({ error: "请输入月额度" });
    expect(parsePtInputToMicro("abc")).toEqual({ error: "请输入有效的数字" });
    expect(parsePtInputToMicro("1,000")).toEqual({ error: "请输入有效的数字" });
    expect(parsePtInputToMicro("1e3")).toEqual({ error: "请输入有效的数字" });
    expect(parsePtInputToMicro("-5")).toEqual({ error: "月额度不能小于 0" });
    expect(parsePtInputToMicro("1.2345678")).toEqual({ error: "最多支持 6 位小数" });
    expect(parsePtInputToMicro(".")).toEqual({ error: "请输入有效的数字" });
    expect(parsePtInputToMicro("99999999999999999999")).toEqual({ error: "月额度数值过大" });
  });

  it("prefixes the pt input with the current effective quota", () => {
    expect(microToPtInput(200_000_000)).toBe("200.00");
    expect(microToPtInput(0)).toBe("0.00");
    expect(microToPtInput(12_345_678)).toBe("12.345678");
  });

  it("canManagePersonalQuota is Owner/Admin only", () => {
    expect(canManagePersonalQuota("owner")).toBe(true);
    expect(canManagePersonalQuota("admin")).toBe(true);
    expect(canManagePersonalQuota("developer")).toBe(false);
    expect(canManagePersonalQuota("viewer")).toBe(false);
    expect(canManagePersonalQuota("")).toBe(false);
  });
});
