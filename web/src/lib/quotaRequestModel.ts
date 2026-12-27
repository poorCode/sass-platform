/**
 * Pure presentation and validation helpers for Quota Requests
 * (GLOSSARY.md Quota Request; docs/architecture/console-ia.md §5.6/§5.9;
 * docs/api/console-api.md §2.10-§2.11). Kept free of React/Next imports so
 * Vitest covers them directly (T-WEB-01, T-PQ-10).
 */
import { formatPt, formatTime } from "./format";
import { buildQueryString } from "./query";
import type { StatusTone } from "./consoleModel";
import type { AdminQuotaRequestItem, QuotaRequestItem } from "./consoleTypes";

/** Inclusive maximum length of a Quota Request reason (matches the schema). */
export const QUOTA_REQUEST_REASON_MAX = 500;

/** Default `status` filter of the Owner/Admin list and the member's pending state. */
export const QUOTA_REQUEST_STATUS_PENDING = "pending";
/** `status=all` filter value of the Owner/Admin list. */
export const QUOTA_REQUEST_STATUS_ALL = "all";

const STATUS_LABELS: Record<string, string> = {
  pending: "待审批",
  approved: "已批准",
  rejected: "已拒绝",
  cancelled: "已取消",
};

const STATUS_TONES: Record<string, StatusTone> = {
  pending: "warning",
  approved: "success",
  rejected: "danger",
  cancelled: "default",
};

export function quotaRequestStatusLabel(status: string): string {
  return STATUS_LABELS[status] ?? status;
}

export function quotaRequestStatusTone(status: string): StatusTone {
  return STATUS_TONES[status] ?? "default";
}

/** Status values in canonical order (pending, approved, rejected, cancelled). */
export function quotaRequestStatusOptions(): { value: string; label: string }[] {
  return ["pending", "approved", "rejected", "cancelled"].map((value) => ({
    value,
    label: quotaRequestStatusLabel(value),
  }));
}

/**
 * Options of the /members 「提额申请」 status filter capsule: 全部 first, then
 * the four statuses (the default filter is 待审批 = pending).
 */
export function quotaRequestFilterOptions(): { value: string; label: string }[] {
  return [{ value: QUOTA_REQUEST_STATUS_ALL, label: "全部" }, ...quotaRequestStatusOptions()];
}

const VALID_STATUS_FILTERS = new Set([
  QUOTA_REQUEST_STATUS_PENDING,
  "approved",
  "rejected",
  "cancelled",
  QUOTA_REQUEST_STATUS_ALL,
]);

/**
 * Normalizes the `/members` `?rq_status=` query value: absent, empty or
 * unknown values fall back to `pending`; `all` is preserved.
 */
export function quotaRequestStatusFromQuery(raw: string | null | undefined): string {
  const value = (raw ?? "").trim();
  return VALID_STATUS_FILTERS.has(value) ? value : QUOTA_REQUEST_STATUS_PENDING;
}

export type QuotaRequestDisplay = {
  requestedText: string;
  statusLabel: string;
  statusTone: StatusTone;
  createdText: string;
  decidedText: string;
  decisionNote: string | null;
  reason: string;
  isPending: boolean;
};

/** Derives the display fields of one Quota Request item. */
export function quotaRequestToDisplay(
  item: QuotaRequestItem,
  timeZone?: string,
): QuotaRequestDisplay {
  return {
    requestedText: `${formatPt(item.requested_pt_micro)} pt`,
    statusLabel: quotaRequestStatusLabel(item.status),
    statusTone: quotaRequestStatusTone(item.status),
    createdText: formatTime(item.created_at, timeZone),
    decidedText: formatTime(item.decided_at, timeZone),
    decisionNote: item.decision_note && item.decision_note.trim() ? item.decision_note : null,
    reason: item.reason,
    isPending: item.status === QUOTA_REQUEST_STATUS_PENDING,
  };
}

const PT_INPUT_RE = /^(\d+)(?:\.(\d+))?$/;
const MAX_QUOTA_REQUEST_MICRO = 9_000_000_000_000_000; // 9e9 pt — safe integer bound

export type QuotaRequestAmountResult =
  | { micro: number; error?: never }
  | { micro?: never; error: string };

/**
 * Parses the 期望额度（pt） input of the 「申请提额」 dialog into micro-pt: a
 * non-empty decimal with at most 6 fractional digits whose value is > 0
 * (e.g. `300` → 300_000_000). Returns a Chinese field error otherwise.
 */
export function parseQuotaRequestAmount(raw: string): QuotaRequestAmountResult {
  const text = raw == null ? "" : String(raw).trim();
  if (!text) return { error: "请输入期望额度" };
  if (text.startsWith("-")) return { error: "期望额度必须大于 0" };
  const m = PT_INPUT_RE.exec(text);
  if (!m) return { error: "请输入有效的数字" };
  const frac = m[2] ?? "";
  if (frac.length > 6) return { error: "最多支持 6 位小数" };
  const whole = Number(m[1]);
  const fracMicro = Number(frac.padEnd(6, "0"));
  const micro = whole * 1_000_000 + fracMicro;
  if (!Number.isSafeInteger(micro) || micro > MAX_QUOTA_REQUEST_MICRO) {
    return { error: "期望额度数值过大" };
  }
  if (micro <= 0) return { error: "期望额度必须大于 0" };
  return { micro };
}

/**
 * Validates the 理由 field: required after trimming, at most 500 characters
 * (the server trims and enforces 1..500). Returns null when valid.
 */
export function quotaRequestReasonError(raw: string): string | null {
  const trimmed = (raw ?? "").trim();
  if (!trimmed) return "请输入申请理由";
  if ([...trimmed].length > QUOTA_REQUEST_REASON_MAX) {
    return `理由不能超过 ${QUOTA_REQUEST_REASON_MAX} 个字符`;
  }
  return null;
}

/** Validates the whole 「申请提额」 form; returns per-field error messages. */
export function validateQuotaRequestForm(input: {
  requested_pt: string;
  reason: string;
}): { requested_pt?: string; reason?: string } {
  const errors: { requested_pt?: string; reason?: string } = {};
  const amount = parseQuotaRequestAmount(input.requested_pt);
  if (amount.error) errors.requested_pt = amount.error;
  const reasonError = quotaRequestReasonError(input.reason);
  if (reasonError) errors.reason = reasonError;
  return errors;
}

/** Returns the session user's pending Quota Request from their history, if any. */
export function pendingQuotaRequestFor(items: readonly QuotaRequestItem[]): QuotaRequestItem | null {
  return items.find((item) => item.status === QUOTA_REQUEST_STATUS_PENDING) ?? null;
}

/**
 * Whether an Owner/Admin may approve or reject the request: only pending
 * requests, and never the caller's own (the server enforces 403 forbidden;
 * the UI disables the buttons with a hint).
 */
export function canApproveQuotaRequest(
  item: Pick<AdminQuotaRequestItem, "user_id" | "status">,
  callerUserID: string | null | undefined,
): boolean {
  if (item.status !== QUOTA_REQUEST_STATUS_PENDING) return false;
  if (callerUserID && item.user_id === callerUserID) return false;
  return true;
}

/** Query state of the /members page (members, invitations and quota requests). */
export type MembersQueryState = {
  mq: string;
  iq: string;
  mcursor: string;
  icursor: string;
  rq_status: string;
  rcursor: string;
};

/**
 * Builds the /members href from the merged query state, dropping empty values
 * ("" drops the key). The quota-request status filter and cursor live in their
 * own `?rq_status=` / `?rcursor=` keys so they never reset the members or
 * invitations lists.
 */
export function quotaRequestHistoryHref(
  current: Partial<MembersQueryState>,
  updates: Partial<MembersQueryState>,
): string {
  const merged: MembersQueryState = {
    mq: current.mq ?? "",
    iq: current.iq ?? "",
    mcursor: current.mcursor ?? "",
    icursor: current.icursor ?? "",
    rq_status: current.rq_status ?? "",
    rcursor: current.rcursor ?? "",
    ...updates,
  };
  const query = buildQueryString(merged);
  return query ? `/members?${query}` : "/members";
}
