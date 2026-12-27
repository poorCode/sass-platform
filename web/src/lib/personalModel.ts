/**
 * Pure presentation helpers for the `/personal` 个人额度 page
 * (docs/architecture/console-ia.md §5.9, docs/api/console-api.md §2.9):
 * Personal API Key mask/label/display derivation plus empty-state decisions.
 * Kept free of React/Next imports so it is unit-tested by Vitest (T-WEB-01).
 */
import { formatPt, formatTime } from "./format";
import type { StatusTone } from "./consoleModel";
export { canManagePersonalQuota } from "./consoleModel";
import type {
  PersonalAPIKeyItem,
  PersonalQuotaItem,
  PersonalQuotaResp,
} from "./consoleTypes";

/** Display timezone shared with format.ts (Asia/Shanghai, UTC+8, no DST). */
const DISPLAY_TIME_ZONE = "Asia/Shanghai";

/** Fixed mask prefix of a Personal API Key display (`sk-••••••••<last4>`). */
export const PERSONAL_KEY_MASK_PREFIX = "sk-••••••••";

/** Masks a key's last 4 characters as `sk-••••••••xxxx`. */
export function personalKeyMask(last4: string): string {
  return `${PERSONAL_KEY_MASK_PREFIX}${last4}`;
}

const PERSONAL_KEY_STATUS_LABELS: Record<string, string> = {
  active: "启用中",
  revoked: "已吊销",
};

const PERSONAL_KEY_STATUS_TONES: Record<string, StatusTone> = {
  active: "success",
  revoked: "danger",
};

export function personalKeyStatusLabel(status: string): string {
  return PERSONAL_KEY_STATUS_LABELS[status] ?? status;
}

export function personalKeyStatusTone(status: string): StatusTone {
  return PERSONAL_KEY_STATUS_TONES[status] ?? "default";
}

/** 「尚未使用」 when the key was never used, else the formatted local time. */
export function personalKeyLastUsedText(
  lastUsedAt: string | null | undefined,
  timeZone?: string,
): string {
  if (!lastUsedAt) return "尚未使用";
  return formatTime(lastUsedAt, timeZone);
}

export type PersonalKeyDisplay = {
  masked: string;
  statusLabel: string;
  statusTone: StatusTone;
  lastUsedText: string;
  createdText: string;
  projectName: string;
};

/** Derives every display field of a personal key card row (payload-first). */
export function personalKeyDisplay(key: PersonalAPIKeyItem, timeZone?: string): PersonalKeyDisplay {
  return {
    masked: key.masked || personalKeyMask(key.last4),
    statusLabel: personalKeyStatusLabel(key.status),
    statusTone: personalKeyStatusTone(key.status),
    lastUsedText: personalKeyLastUsedText(key.last_used_at, timeZone),
    createdText: formatTime(key.created_at, timeZone),
    projectName: key.project_name || "—",
  };
}

/**
 * Whether to show the「生成我的 API Key」empty state: no current key, an
 * active Project to bind to, and no load error. Without an active Project the
 * card shows the create-project hint instead.
 */
export function shouldShowPersonalKeyEmptyState(input: {
  key: PersonalAPIKeyItem | null;
  hasActiveProject: boolean;
  error: boolean;
}): boolean {
  return input.key === null && input.hasActiveProject && !input.error;
}

// ---------------------------------------------------------------------------
// Personal Quota (console-ia §5.9 额度卡/额度规则卡, §5.6 成员页个人额度列/弹窗)
// ---------------------------------------------------------------------------

export type PersonalQuotaDisplay = {
  /** Used pt this Quota Period, e.g. `42.50 pt`. */
  usedText: string;
  /** Effective monthly quota, e.g. `200.00 pt`. */
  monthlyText: string;
  /** Remaining pt (can be negative when overspent). */
  remainingText: string;
  /** Used / quota ratio (can exceed 1). */
  percent: number;
  /** `21.3%` (or `106.3%` when overspent). */
  percentText: string;
  /** Progress bar width clamped to 0..100. */
  progressPercent: number;
  exhausted: boolean;
  statusLabel: string;
  statusTone: StatusTone;
  /** `已超支 2.50 pt` when used > quota, else null. */
  overText: string | null;
  sourceLabel: string;
  /** `2026-12-01 08:00 → 2027-01-01 08:00` (display timezone). */
  periodText: string;
  /** `2027-01-01 08:00 重置`. */
  resetText: string;
  /** Month KPI (requests / tokens / pt / covered models). */
  monthRequestsText: string;
  monthTokensText: string;
  monthPtText: string;
  monthCoveredModelsText: string;
};

const SOURCE_LABELS: Record<string, string> = {
  set: "管理员设置",
  default: "平台默认",
};

/** `管理员设置` for an admin-set row, `平台默认` when inherited. */
export function personalQuotaSourceLabel(source: string | null | undefined): string {
  if (!source) return "—";
  return SOURCE_LABELS[source] ?? source;
}

/**
 * Formats a reset timestamp as `YYYY-MM-DD HH:mm 重置` in the display timezone
 * (Asia/Shanghai) so server and client output match; `—` when absent/invalid.
 */
export function formatResetAt(
  value: string | null | undefined,
  timeZone = DISPLAY_TIME_ZONE,
): string {
  const full = formatTime(value, timeZone);
  if (full === "—") return full;
  return `${full.slice(0, 16)} 重置`;
}

function formatMinute(value: string | null | undefined, timeZone = DISPLAY_TIME_ZONE): string {
  const full = formatTime(value, timeZone);
  return full === "—" ? full : full.slice(0, 16);
}

/**
 * Formats the monthly reset schedule in the display timezone from a month
 * boundary timestamp, e.g. `每月 1 日 08:00（Asia/Shanghai）` for the UTC
 * month start `2026-12-01T00:00:00Z` (UTC+8).
 */
export function resetScheduleText(
  monthBoundary: string | null | undefined,
  timeZone = DISPLAY_TIME_ZONE,
): string {
  const full = formatTime(monthBoundary, timeZone);
  if (full === "—") return full;
  const match = /^\d{4}-(\d{2})-(\d{2}) (\d{2}):(\d{2})/.exec(full);
  if (!match) return full;
  const [, , dd, hh, min] = match;
  return `每月 ${Number(dd)} 日 ${hh}:${min}（${timeZone}）`;
}

function formatPoints(micro: number): string {
  return `${formatPt(micro)} pt`;
}

function formatRatioPercent(ratio: number): string {
  if (!Number.isFinite(ratio)) return "0.0%";
  return `${(ratio * 100).toFixed(1)}%`;
}

function formatIntCount(value: number): string {
  if (!Number.isFinite(value)) return "—";
  return Math.round(value).toLocaleString("en-US");
}

/** Derives every display field of the `/personal` 额度卡 from the payload. */
export function personalQuotaDisplay(q: PersonalQuotaResp): PersonalQuotaDisplay {
  const monthly = q.monthly_pt_micro;
  const used = q.used_pt_micro;
  const exhausted = Boolean(q.exhausted);
  const ratio = monthly > 0 ? used / monthly : 0;
  const progress = monthly > 0 ? Math.min(100, Math.max(0, (used / monthly) * 100)) : 100;
  const overMicro = used > monthly ? used - monthly : 0;
  return {
    usedText: formatPoints(used),
    monthlyText: formatPoints(monthly),
    remainingText: formatPoints(monthly - used),
    percent: ratio,
    percentText: formatRatioPercent(ratio),
    progressPercent: progress,
    exhausted,
    statusLabel: exhausted ? "已用尽" : "启用中",
    statusTone: exhausted ? "danger" : "success",
    overText: overMicro > 0 ? `已超支 ${formatPoints(overMicro)}` : null,
    sourceLabel: personalQuotaSourceLabel(q.source),
    periodText: `${formatMinute(q.period_start)} → ${formatMinute(q.period_end)}`,
    resetText: formatResetAt(q.reset_at),
    monthRequestsText: formatIntCount(q.month.requests),
    monthTokensText: formatIntCount(q.month.total_tokens),
    monthPtText: formatPoints(q.month.pt_micro),
    monthCoveredModelsText: formatIntCount(q.month.covered_models),
  };
}

export type MemberPersonalQuotaDisplay = {
  monthlyText: string;
  usedText: string;
  sourceLabel: string;
  sourceSet: boolean;
  exhausted: boolean;
};

/**
 * Derives the `/members` 个人额度 cell from a member's `personal_quota`
 * payload (Owner/Admin only): current quota pt, this month's used pt, source
 * marker (默认 / 已设置) and exhausted flag.
 */
export function resolvePersonalQuota(q: PersonalQuotaItem): MemberPersonalQuotaDisplay {
  const sourceSet = q.source === "set";
  return {
    monthlyText: formatPoints(q.monthly_pt_micro),
    usedText: formatPoints(q.used_pt_micro),
    sourceLabel: sourceSet ? "已设置" : "平台默认",
    sourceSet,
    exhausted: q.used_pt_micro >= q.monthly_pt_micro,
  };
}

/** The quota input value shown in the 设置额度 dialog (e.g. `200.00`). */
export function microToPtInput(micro: number): string {
  if (!Number.isFinite(micro)) return "0.00";
  const neg = micro < 0;
  const abs = Math.abs(Math.round(micro));
  const whole = Math.floor(abs / 1_000_000);
  let frac = (abs % 1_000_000).toString().padStart(6, "0").replace(/0+$/, "");
  if (frac.length < 2) frac = frac.padEnd(2, "0");
  return `${neg ? "-" : ""}${whole}.${frac}`;
}

export type PtInputParseResult = { micro: number; error?: never } | { micro?: never; error: string };

const PT_INPUT_RE = /^(\d+)(?:\.(\d+))?$/;
const MAX_SANE_MICRO = 9_000_000_000_000_000; // 9e9 pt — well below Number.MAX_SAFE_INTEGER

/**
 * Parses the 月额度（pt） form input into micro-pt: a non-negative decimal
 * with at most 6 fractional digits (e.g. `200.00` → 200_000_000). Empty,
 * non-numeric, negative, >6 decimals or absurdly large values return a
 * Chinese error string for the form field.
 */
export function parsePtInputToMicro(raw: string): PtInputParseResult {
  if (raw === null || raw === undefined) return { error: "请输入月额度" };
  const text = String(raw).trim();
  if (!text) return { error: "请输入月额度" };
  if (text.startsWith("-")) return { error: "月额度不能小于 0" };
  const m = PT_INPUT_RE.exec(text);
  if (!m) return { error: "请输入有效的数字" };
  const frac = m[2] ?? "";
  if (frac.length > 6) return { error: "最多支持 6 位小数" };
  const whole = Number(m[1]);
  const fracMicro = Number(frac.padEnd(6, "0"));
  const micro = whole * 1_000_000 + fracMicro;
  if (!Number.isSafeInteger(micro) || micro > MAX_SANE_MICRO) {
    return { error: "月额度数值过大" };
  }
  return { micro };
}
