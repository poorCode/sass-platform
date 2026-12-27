/**
 * JSON shapes of the `/console/api` responses consumed by the W2 console
 * pages (docs/api/console-api.md §2, backend/console-api/console-api.api).
 */
import type { UsageBucket, UsageResp } from "./consoleModel";

export type { UsageBucket, UsageResp };

export type ProjectItem = {
  id: string;
  name: string;
  status: string;
  created_at: string;
  updated_at: string;
  archived_at: string | null;
};

export type ProjectListResp = {
  items: ProjectItem[];
  next_cursor: string | null;
};

export type APIKeyItem = {
  id: string;
  name: string;
  last4: string;
  status: string;
  expires_at: string | null;
  last_used_at: string | null;
  created_by: string;
  created_at: string;
};

export type APIKeyListResp = {
  items: APIKeyItem[];
  next_cursor: string | null;
};

export type APIKeySecretResp = {
  key: APIKeyItem;
  secret: string;
};

/** Effective personal quota view of a member (`GET /members`, Owner/Admin only). */
export type PersonalQuotaItem = {
  monthly_pt_micro: number;
  used_pt_micro: number;
  source: "set" | "default" | string;
};

export type MemberItem = {
  id: string;
  user_id: string;
  email: string;
  role: string;
  status: string;
  joined_at: string;
  last_login_at?: string | null;
  personal_quota?: PersonalQuotaItem | null;
  pending_quota_request?: PendingQuotaRequestItem | null;
};

export type MemberListResp = {
  items: MemberItem[];
  next_cursor: string | null;
};

export type InvitationItem = {
  id: string;
  email: string;
  role: string;
  status: string;
  expires_at: string;
  invited_by: string;
  created_at: string;
};

export type InvitationListResp = {
  items: InvitationItem[];
  next_cursor: string | null;
};

export type InvitationCreatedResp = {
  invitation: InvitationItem;
  invite_link: string;
  token: string;
};

export type OrgItem = {
  id: string;
  name: string;
  status: string;
  created_at: string;
};

export type UsageSummarySeriesPoint = {
  bucket_start: string;
  requests: number;
  total_tokens: number;
  error_rate: number;
};

export type UsageSummaryResp = {
  requests: number;
  total_tokens: number;
  error_rate: number;
  avg_latency_ms: number;
  series: UsageSummarySeriesPoint[];
};

export type ExportJobResp = {
  id: string;
  status: string;
  download_url: string | null;
  row_count: number | null;
  error: string | null;
  created_at: string;
  completed_at: string | null;
};

export type CallRecordItem = {
  request_id: string;
  project_id: string;
  api_key_id: string;
  endpoint: string;
  stream: boolean;
  model: string | null;
  http_status: number;
  error_code: string | null;
  error_message: string | null;
  latency_ms: number;
  ttft_ms: number | null;
  metered: boolean;
  usage_note: string | null;
  token_snapshot: Record<string, unknown> | null;
  upstream_error: Record<string, unknown> | null;
  recorded_at: string;
};

export type CallRecordListResp = {
  items: CallRecordItem[];
  next_cursor: string | null;
};

export type UsageEventLocator = {
  request_id: string;
  found: boolean;
  status: string;
};

export type CallRecordDetailResp = {
  record: CallRecordItem;
  usage_event_found: boolean;
  usage_event: UsageEventLocator;
};

export type ModelPriceItem = {
  input_price: number;
  output_price: number;
  cache_read_price: number | null;
  cache_write_price: number | null;
  effective_from: string;
  effective_to: string | null;
};

export type ModelItem = {
  id: string;
  model_name: string;
  provider: string;
  modalities: string[];
  context_window: number;
  max_output_tokens: number;
  status: string;
  deprecated_at: string | null;
  price: ModelPriceItem;
  /** pt 倍率 (1_000_000 = 1.000000; 0 = 不扣预算模型). */
  pt_multiplier_micro: number;
  /** Discounted pt unit prices; null when the source price / current price is null. */
  pt_input_price: number | null;
  pt_output_price: number | null;
  pt_cache_read_price: number | null;
  pt_cache_write_price: number | null;
  billing_unit: string;
  created: number;
};

export type ModelListResp = {
  items: ModelItem[];
  next_cursor: string | null;
};

export type ModelPriceExtreme = {
  model_name: string;
  input_price: number;
};

export type ModelSummaryResp = {
  available_count: number;
  non_budget_count: number;
  max_input_price: ModelPriceExtreme | null;
  min_input_price: ModelPriceExtreme | null;
};

export type AuditEventItem = {
  event_id: string;
  actor: string;
  action: string;
  target_type: string;
  target_id: string;
  before: Record<string, unknown> | null;
  after: Record<string, unknown> | null;
  ip: string;
  user_agent: string;
  created_at: string;
};

export type AuditEventListResp = {
  items: AuditEventItem[];
  next_cursor: string | null;
};

/** Personal API Key metadata (`GET/POST /personal/api-key`, §2.9). */
export type PersonalAPIKeyItem = {
  key_id: string;
  last4: string;
  masked: string;
  status: string;
  created_at: string;
  last_used_at: string | null;
  expires_at: string | null;
  project_id: string;
  project_name: string;
};

export type PersonalAPIKeyResp = {
  key: PersonalAPIKeyItem | null;
  has_active_project: boolean;
};

export type PersonalAPIKeySecretResp = {
  key: PersonalAPIKeyItem;
  secret: string;
};

/** Current UTC Quota Period KPI (`GET /personal/quota`). */
export type PersonalQuotaPeriodKPI = {
  requests: number;
  total_tokens: number;
  pt_micro: number;
  covered_models: number;
};

/** `GET /personal/quota` response (docs/api/console-api.md §2.10). */
export type PersonalQuotaResp = {
  monthly_pt_micro: number;
  used_pt_micro: number;
  remaining_pt_micro: number;
  source: "set" | "default" | string;
  default_monthly_pt_micro: number;
  period_start: string;
  period_end: string;
  reset_at: string;
  exhausted: boolean;
  month: PersonalQuotaPeriodKPI;
};

/** One model's share of a personal usage bucket (「总量 / 按模型」). */
export type PersonalUsageModelSlice = {
  model_id: string;
  model_name: string;
  requests: number;
  total_tokens: number;
  pt_micro: number;
};

/** One ascending UTC hour/day bucket of `GET /personal/usage` (§2.11). */
export type PersonalUsageBucket = {
  bucket_start: string;
  requests: number;
  total_tokens: number;
  pt_micro: number;
  models: PersonalUsageModelSlice[];
};

/** Range totals of `GET /personal/usage` (the caller's own calls only). */
export type PersonalUsageTotals = {
  requests: number;
  total_tokens: number;
  pt_micro: number;
  covered_models: number;
};

/** One row of the `GET /personal/usage` 按模型细分 breakdown. */
export type PersonalUsageModelRow = {
  model_id: string;
  model_name: string;
  requests: number;
  input_tokens: number;
  cache_read_tokens: number;
  total_tokens: number;
  cache_hit_rate: number | null;
  pt_micro: number;
  share: number;
};

/** `GET /personal/usage` response (docs/api/console-api.md §2.11). */
export type PersonalUsageResp = {
  granularity: string;
  from: string;
  to: string;
  model: string;
  totals: PersonalUsageTotals;
  buckets: PersonalUsageBucket[];
  by_model: PersonalUsageModelRow[];
};

/** Quota Request of the session user (`GET/POST /personal/quota-requests`, `POST .../cancel`). */
export type QuotaRequestItem = {
  request_id: string;
  requested_pt_micro: number;
  reason: string;
  status: string;
  decision_note: string | null;
  decided_at: string | null;
  created_at: string;
  updated_at: string;
};

export type QuotaRequestListResp = {
  items: QuotaRequestItem[];
  next_cursor: string | null;
};

/** Quota Request in the Owner/Admin list and decide responses (`GET /quota-requests`). */
export type AdminQuotaRequestItem = QuotaRequestItem & {
  user_id: string;
  email: string;
  decided_by: string | null;
};

export type AdminQuotaRequestListResp = {
  items: AdminQuotaRequestItem[];
  next_cursor: string | null;
};

/** Pending Quota Request summary embedded in `GET /members` (Owner/Admin only). */
export type PendingQuotaRequestItem = {
  request_id: string;
  requested_pt_micro: number;
  created_at: string;
};
