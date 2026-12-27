/**
 * Pure business-page logic for the W2 console pages (docs/architecture/console-ia.md
 * §5, §7, docs/api/console-api.md §3): RBAC button visibility, status labels,
 * form validation, usage/query builders, usage aggregation and error-class
 * helpers. No React or Next.js imports so Vitest covers it directly (T-WEB-01).
 */
import { isApiError, userFacingError } from "./errors";
import { buildQueryString, type QueryParams } from "./query";

// ---------------------------------------------------------------------------
// RBAC (docs/api/console-api.md §3, console-ia §5/§6/§7)
// ---------------------------------------------------------------------------

export type OrgRole = "owner" | "admin" | "developer" | "viewer";

const ROLE_SET: ReadonlySet<string> = new Set(["owner", "admin", "developer", "viewer"]);

function isRole(role: string | null | undefined, roles: readonly OrgRole[]): boolean {
  return !!role && ROLE_SET.has(role) && roles.includes(role as OrgRole);
}

/** API Key write actions (create/rename/disable/enable/rotate/revoke). */
export function canWriteKeys(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin", "developer"]);
}

/** Project create/rename/archive/unarchive/delete. */
export function canManageProjects(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin"]);
}

/** Invitation create/resend/revoke, member removal and non-owner role changes. */
export function canManageInvitations(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin"]);
}

/** Organization rename. */
export function canManageOrg(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin"]);
}

/** Granting or revoking the Owner role is Owner-only. */
export function canManageOwner(role: string | null | undefined): boolean {
  return isRole(role, ["owner"]);
}

/** `last_login_at` is returned only to Owner/Admin (ADR-0022). */
export function canSeeLastLogin(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin"]);
}

/**
 * Personal quota management (`PATCH /members/:id/personal-quota`, the
 * `personal_quota` field of `GET /members` and the 个人额度 column / 设置额度
 * dialog): Owner/Admin only (docs/api/console-api.md §3).
 */
export function canManagePersonalQuota(role: string | null | undefined): boolean {
  return isRole(role, ["owner", "admin"]);
}

/** Roles a caller may assign to a member in the role Select. */
export function memberRoleOptions(callerRole: string | null | undefined): OrgRole[] {
  if (callerRole === "owner") return ["owner", "admin", "developer", "viewer"];
  if (callerRole === "admin") return ["admin", "developer", "viewer"];
  return [];
}

// ---------------------------------------------------------------------------
// Labels and tones
// ---------------------------------------------------------------------------

export type StatusTone = "default" | "accent" | "success" | "warning" | "danger";

const KEY_STATUS_LABELS: Record<string, string> = {
  active: "启用中",
  disabled: "已禁用",
  revoked: "已吊销",
};

const KEY_STATUS_TONES: Record<string, StatusTone> = {
  active: "success",
  disabled: "warning",
  revoked: "danger",
};

export function keyStatusLabel(status: string): string {
  return KEY_STATUS_LABELS[status] ?? status;
}

export function keyStatusTone(status: string): StatusTone {
  return KEY_STATUS_TONES[status] ?? "default";
}

const PROJECT_STATUS_LABELS: Record<string, string> = {
  active: "活跃",
  archived: "已归档",
};

export function projectStatusLabel(status: string): string {
  return PROJECT_STATUS_LABELS[status] ?? status;
}

const MEMBER_STATUS_LABELS: Record<string, string> = {
  active: "正常",
  removed: "已移除",
};

export function memberStatusLabel(status: string): string {
  return MEMBER_STATUS_LABELS[status] ?? status;
}

const INVITATION_STATUS_LABELS: Record<string, string> = {
  pending: "待接受",
  accepted: "已接受",
  revoked: "已撤销",
  expired: "已过期",
};

export function invitationStatusLabel(status: string): string {
  return INVITATION_STATUS_LABELS[status] ?? status;
}

/** Masks a key's last 4 characters as `sk-…xxxx`. */
export function maskApiKey(last4: string): string {
  return `sk-…${last4}`;
}

const USAGE_NOTE_LABELS: Record<string, string> = {
  preflight_rejected: "请求在调用上游前被平台拒绝，未调用上游，不计费。",
  usage_missing_interrupted: "流式调用中断且上游未返回用量，token 按已生成内容估算。",
};

/** Chinese explanation of a CallRecord `usage_note`, or the raw value when unknown. */
export function usageNoteLabel(note: string | null | undefined): string | null {
  if (!note) return null;
  return USAGE_NOTE_LABELS[note] ?? note;
}

// ---------------------------------------------------------------------------
// Form validation (client-side; the server remains authoritative)
// ---------------------------------------------------------------------------

export type CreateKeyFormValues = { name: string; expiresAt: string };

const MAX_NAME_LENGTH = 64;

export function validateCreateKeyForm(
  values: CreateKeyFormValues,
  now: Date = new Date(),
): { name?: string; expiresAt?: string } {
  const errors: { name?: string; expiresAt?: string } = {};
  if (!values.name.trim()) errors.name = "请输入 Key 名称";
  else if (values.name.trim().length > MAX_NAME_LENGTH) errors.name = `名称最多 ${MAX_NAME_LENGTH} 个字符`;
  if (values.expiresAt.trim()) {
    const when = new Date(values.expiresAt);
    if (Number.isNaN(when.getTime())) {
      errors.expiresAt = "请输入有效的过期时间";
    } else if (when.getTime() <= now.getTime()) {
      errors.expiresAt = "过期时间必须晚于当前时间";
    } else if (when.getTime() > now.getTime() + 365 * 24 * 60 * 60 * 1000) {
      errors.expiresAt = "过期时间最多为 1 年后";
    }
  }
  return errors;
}

export function validateCreateProjectName(name: string): string | null {
  const trimmed = name.trim();
  if (!trimmed) return "请输入项目名称";
  if (trimmed.length > MAX_NAME_LENGTH) return `项目名称最多 ${MAX_NAME_LENGTH} 个字符`;
  return null;
}

/** Validates a non-empty rename input (`label` is the Chinese noun, e.g. 项目). */
export function validateRename(name: string, label: string): string | null {
  const trimmed = name.trim();
  if (!trimmed) return `请输入${label}名称`;
  if (trimmed.length > MAX_NAME_LENGTH) return `${label}名称最多 ${MAX_NAME_LENGTH} 个字符`;
  return null;
}

export function validateOrgName(name: string): string | null {
  return validateRename(name, "组织");
}

export type InviteFormValues = { email: string; role: string };

export function validateInviteForm(values: InviteFormValues): { email?: string; role?: string } {
  const errors: { email?: string; role?: string } = {};
  const email = values.email.trim();
  if (!email) errors.email = "请输入邮箱";
  else if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) errors.email = "请输入有效的邮箱地址";
  if (!values.role) errors.role = "请选择角色";
  return errors;
}

// ---------------------------------------------------------------------------
// Cursor-paginated list page sizes (console lists; ops lists use 20 too)
// ---------------------------------------------------------------------------

/**
 * Page size of every console cursor-paginated list (`/keys`, `/logs`,
 * `/projects`, `/members` members + invitations). Matches the ops console's
 * 20 per page; the backend default stays 50 / max 100 (console-api.md §4).
 */
export const CONSOLE_LIST_LIMIT = 20;

// ---------------------------------------------------------------------------
// Overview / usage ranges and query builders
// ---------------------------------------------------------------------------

export const OVERVIEW_RANGES = ["24h", "7d", "30d"] as const;
export type OverviewRange = (typeof OVERVIEW_RANGES)[number];

export const USAGE_RANGES = [
  { value: "24h", label: "近 24 小时" },
  { value: "7d", label: "近 7 天" },
  { value: "30d", label: "近 30 天" },
  { value: "90d", label: "近 90 天" },
  { value: "custom", label: "自定义" },
] as const;
export type UsageRange = (typeof USAGE_RANGES)[number]["value"];

const USAGE_RANGE_HOURS: Record<Exclude<UsageRange, "custom">, number> = {
  "24h": 24,
  "7d": 7 * 24,
  "30d": 30 * 24,
  "90d": 90 * 24,
};

export function isOverviewRange(value: string | null | undefined): value is OverviewRange {
  return value === "24h" || value === "7d" || value === "30d";
}

/** Converts a preset usage range to an RFC 3339 UTC `{from, to}` pair. */
export function usageRangeToFromTo(
  range: Exclude<UsageRange, "custom">,
  now: Date = new Date(),
): { from: string; to: string } {
  const from = new Date(now.getTime() - USAGE_RANGE_HOURS[range] * 60 * 60 * 1000);
  return { from: from.toISOString().replace(/\.\d{3}Z$/, "Z"), to: now.toISOString().replace(/\.\d{3}Z$/, "Z") };
}

export type ParsedUsageRange = { range: UsageRange; from?: string; to?: string };

function isRfc3339Utc(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$/.test(value)) return false;
  return !Number.isNaN(new Date(value).getTime());
}

/** Validates custom UTC bounds (`from < to`); null when missing or invalid. */
function customBounds(
  from: string | null | undefined,
  to: string | null | undefined,
): { from: string; to: string } | null {
  if (from && to && isRfc3339Utc(from) && isRfc3339Utc(to) && new Date(from) < new Date(to)) {
    return { from, to };
  }
  return null;
}

/**
 * Resolves the `?range=` URL value into the effective range. Unknown values
 * fall back to the default 7d; `custom` requires valid UTC `from`/`to` bounds
 * with from < to, otherwise it also falls back to 7d.
 */
export function parseUsageRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
): ParsedUsageRange {
  if (range === "custom") {
    const bounds = customBounds(from, to);
    return bounds ? { range: "custom", ...bounds } : { range: "7d" };
  }
  if (range === "24h" || range === "30d" || range === "90d" || range === "7d") {
    return { range };
  }
  return { range: "7d" };
}

// ---------------------------------------------------------------------------
// /logs time range presets (console-ia §5.4; the filter capsule carries a
// `range=24h|7d|30d|custom` param alongside from/to, matching /usage)
// ---------------------------------------------------------------------------

export const LOGS_RANGES = [
  { value: "24h", label: "近 24 小时" },
  { value: "7d", label: "近 7 天" },
  { value: "30d", label: "近 30 天" },
] as const;
export type LogsRange = (typeof LOGS_RANGES)[number]["value"] | "custom";

export type ParsedLogsRange = { range: LogsRange; from?: string; to?: string };

/**
 * Resolves the /logs `?range=`/`?from=`/`?to=` URL values. With no `range`,
 * a legacy link carrying valid `from`/`to` is treated as `custom`;
 * otherwise the default is `24h` (matching the API default window).
 * `custom` without valid bounds falls back to the default `24h`.
 */
export function parseLogsRange(
  range: string | null | undefined,
  from: string | null | undefined,
  to: string | null | undefined,
): ParsedLogsRange {
  if (range === "custom") {
    const bounds = customBounds(from, to);
    return bounds ? { range: "custom", ...bounds } : { range: "24h" };
  }
  if (range === "24h" || range === "7d" || range === "30d") {
    return { range };
  }
  const bounds = customBounds(from, to);
  return bounds ? { range: "custom", ...bounds } : { range: "24h" };
}

/** Effective RFC 3339 UTC bounds for a parsed /logs range. */
export function logsRangeBounds(
  parsed: ParsedLogsRange,
  now: Date = new Date(),
): { from: string; to: string } {
  if (parsed.range === "custom") {
    return { from: parsed.from ?? "", to: parsed.to ?? "" };
  }
  return usageRangeToFromTo(parsed.range, now);
}

/** Capsule label text: "筛选名" or "筛选名：当前值" when a value is set. */
export function capsuleLabel(name: string, value: string): string {
  return value ? `${name}：${value}` : name;
}

/**
 * Validates a custom date range (UTC RFC 3339 bounds): both bounds present
 * and parseable, `from < to`, and — when `maxDays` is set — the span is at
 * most `maxDays` days. Returns a Chinese error message, or null when valid.
 */
export function validateDateRange(
  from: string,
  to: string,
  opts: { maxDays?: number } = {},
): string | null {
  if (!from || !to) return "请输入有效的自定义时间范围";
  const start = new Date(from);
  const end = new Date(to);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
    return "请输入有效的自定义时间范围";
  }
  if (start >= end) return "开始时间必须早于结束时间";
  if (opts.maxDays && end.getTime() - start.getTime() > opts.maxDays * 24 * 60 * 60 * 1000) {
    return `时间范围最长为 ${opts.maxDays} 天`;
  }
  return null;
}

/** Clears the /logs list filters while keeping the project context. */
export function buildLogsClearQuery(projectId: string | null | undefined): string {
  return buildQueryString({ project: projectId ?? "" });
}

export type UsageQueryInput = {
  granularity?: string;
  dimension?: string;
  project?: string;
  key?: string;
  model?: string;
  from?: string;
  to?: string;
};

export function buildUsageQuery(input: UsageQueryInput): string {
  return buildQueryString({
    granularity: input.granularity,
    dimension: input.dimension,
    project: input.project,
    key: input.key,
    model: input.model,
    from: input.from,
    to: input.to,
  });
}

export type CallRecordsQueryInput = {
  project?: string;
  key?: string;
  model?: string;
  status?: string;
  error_code?: string;
  request_id?: string;
  from?: string;
  to?: string;
  sort?: string;
  limit?: number;
  cursor?: string;
};

export function buildCallRecordsQuery(input: CallRecordsQueryInput): string {
  const params: QueryParams = {
    project: input.project,
    key: input.key,
    model: input.model,
    status: input.status,
    error_code: input.error_code,
    request_id: input.request_id,
    from: input.from,
    to: input.to,
    sort: input.sort,
    limit: input.limit,
    cursor: input.cursor,
  };
  return buildQueryString(params);
}

// ---------------------------------------------------------------------------
// Usage aggregation (GET /usage buckets → KPIs, trend series, model ranking)
// ---------------------------------------------------------------------------

export type UsageBucket = {
  bucket_start: string;
  dimension_value: string;
  project_id: string;
  api_key_id: string;
  model_id: string;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  total_tokens: number;
  interrupted_requests: number;
  estimated_events: number;
};

export type UsageResp = {
  granularity: string;
  dimension: string;
  buckets: UsageBucket[];
};

export type UsageTotals = {
  requests: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  total_tokens: number;
  interrupted_requests: number;
  estimated_events: number;
};

export function usageTotals(buckets: readonly UsageBucket[]): UsageTotals {
  const totals: UsageTotals = {
    requests: 0,
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    total_tokens: 0,
    interrupted_requests: 0,
    estimated_events: 0,
  };
  for (const b of buckets) {
    totals.requests += b.requests;
    totals.input_tokens += b.input_tokens;
    totals.output_tokens += b.output_tokens;
    totals.cache_read_tokens += b.cache_read_tokens;
    totals.total_tokens += b.total_tokens;
    totals.interrupted_requests += b.interrupted_requests;
    totals.estimated_events += b.estimated_events;
  }
  return totals;
}

export type UsageSeriesPoint = { bucket: string; requests: number; total_tokens: number };

/** Collapses the dimension rows into one ascending series keyed by bucket_start. */
export function buildUsageSeries(buckets: readonly UsageBucket[]): UsageSeriesPoint[] {
  const byBucket = new Map<string, UsageSeriesPoint>();
  for (const b of buckets) {
    const point = byBucket.get(b.bucket_start) ?? { bucket: b.bucket_start, requests: 0, total_tokens: 0 };
    point.requests += b.requests;
    point.total_tokens += b.total_tokens;
    byBucket.set(b.bucket_start, point);
  }
  return [...byBucket.values()].sort((a, b) => a.bucket.localeCompare(b.bucket));
}

export type ModelRankingRow = { name: string; total_tokens: number; requests: number };

/** Ranks dimension values (model names) by total_tokens descending. */
export function rankUsageByModel(buckets: readonly UsageBucket[]): ModelRankingRow[] {
  const byName = new Map<string, ModelRankingRow>();
  for (const b of buckets) {
    const name = b.dimension_value || b.model_id;
    const row = byName.get(name) ?? { name, total_tokens: 0, requests: 0 };
    row.total_tokens += b.total_tokens;
    row.requests += b.requests;
    byName.set(name, row);
  }
  return [...byName.values()].sort(
    (a, b) => b.total_tokens - a.total_tokens || a.name.localeCompare(b.name),
  );
}

// ---------------------------------------------------------------------------
// Async CSV export status
// ---------------------------------------------------------------------------

export type ExportJobStatus = "pending" | "running" | "completed" | "failed" | "expired";

const EXPORT_STATUS_LABELS: Record<ExportJobStatus, string> = {
  pending: "排队中",
  running: "生成中",
  completed: "已完成",
  failed: "失败",
  expired: "已过期",
};

export type ExportStatusView = { label: string; done: boolean; failed: boolean; terminal: boolean };

/** Maps an export job status to its Chinese label and lifecycle flags. */
export function resolveExportStatus(status: string): ExportStatusView {
  const known = status in EXPORT_STATUS_LABELS ? (status as ExportJobStatus) : "pending";
  return {
    label: EXPORT_STATUS_LABELS[known],
    done: known === "completed",
    failed: known === "failed" || known === "expired",
    terminal: known === "completed" || known === "failed" || known === "expired",
  };
}

// ---------------------------------------------------------------------------
// Error-class helpers (console-ia §7: 401 → /login, 403 无权限, inline error card)
// ---------------------------------------------------------------------------

export function isUnauthorized(error: unknown): boolean {
  return isApiError(error) && error.status === 401;
}

export function isForbidden(error: unknown): boolean {
  return isApiError(error) && error.status === 403;
}

export type ConsoleActionError = {
  message: string;
  requestId: string | null;
  status: number | null;
};

/** Maps any thrown error to the inline error card copy (message + request_id). */
export function consoleActionError(error: unknown): ConsoleActionError {
  const info = userFacingError(error);
  return {
    message: info.message,
    requestId: info.requestId,
    status: isApiError(error) ? error.status : null,
  };
}


// ---------------------------------------------------------------------------
// Member avatar tone (stable per email; the template never loads remote images)
// ---------------------------------------------------------------------------

const AVATAR_TONES = ["blue-light", "sky", "emerald", "rose", "indigo", "green-dark"] as const;
export type AvatarTone = (typeof AVATAR_TONES)[number];

/** Deterministic initials-avatar tone family for an email address. */
export function avatarToneForEmail(email: string): AvatarTone {
  let hash = 0;
  for (let i = 0; i < email.length; i++) {
    hash = (hash * 31 + email.charCodeAt(i)) >>> 0;
  }
  return AVATAR_TONES[hash % AVATAR_TONES.length];
}

/** Re-export of the IMP-17 troubleshooting copy builder (single source). */
export { troubleshootingCopy as buildTroubleshootingText } from "./errorCatalog";
