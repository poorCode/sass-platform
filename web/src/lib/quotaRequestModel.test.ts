import { describe, expect, it } from "vitest";
import {
  canApproveQuotaRequest,
  pendingQuotaRequestFor,
  parseQuotaRequestAmount,
  quotaRequestHistoryHref,
  quotaRequestReasonError,
  quotaRequestStatusFromQuery,
  quotaRequestStatusLabel,
  quotaRequestFilterOptions,
  quotaRequestStatusOptions,
  quotaRequestStatusTone,
  quotaRequestToDisplay,
  validateQuotaRequestForm,
  QUOTA_REQUEST_REASON_MAX,
  QUOTA_REQUEST_STATUS_ALL,
  QUOTA_REQUEST_STATUS_PENDING,
  type QuotaRequestDisplay,
} from "./quotaRequestModel";
import type { AdminQuotaRequestItem, QuotaRequestItem } from "./consoleTypes";

const req: QuotaRequestItem = {
  request_id: "qtr_01ABC",
  requested_pt_micro: 300_000_000,
  reason: "batch jobs need more budget",
  status: "pending",
  decision_note: null,
  decided_at: null,
  created_at: "2026-12-27T02:00:00Z",
  updated_at: "2026-12-27T02:00:00Z",
};

describe("quota request pure helpers (console-ia §5.6/§5.9, console-api §2.10-§2.11)", () => {
  it("maps statuses to Chinese labels and tones", () => {
    expect(quotaRequestStatusLabel("pending")).toBe("待审批");
    expect(quotaRequestStatusLabel("approved")).toBe("已批准");
    expect(quotaRequestStatusLabel("rejected")).toBe("已拒绝");
    expect(quotaRequestStatusLabel("cancelled")).toBe("已取消");
    expect(quotaRequestStatusLabel("weird")).toBe("weird");
    expect(quotaRequestStatusTone("pending")).toBe("warning");
    expect(quotaRequestStatusTone("approved")).toBe("success");
    expect(quotaRequestStatusTone("rejected")).toBe("danger");
    expect(quotaRequestStatusTone("cancelled")).toBe("default");
    expect(quotaRequestStatusTone("weird")).toBe("default");
  });

  it("exposes the members filter capsule options and the pending/all constants", () => {
    expect(quotaRequestStatusOptions()).toEqual([
      { value: "pending", label: "待审批" },
      { value: "approved", label: "已批准" },
      { value: "rejected", label: "已拒绝" },
      { value: "cancelled", label: "已取消" },
    ]);
    expect(quotaRequestFilterOptions()).toEqual([
      { value: "all", label: "全部" },
      { value: "pending", label: "待审批" },
      { value: "approved", label: "已批准" },
      { value: "rejected", label: "已拒绝" },
      { value: "cancelled", label: "已取消" },
    ]);
    expect(QUOTA_REQUEST_STATUS_PENDING).toBe("pending");
    expect(QUOTA_REQUEST_STATUS_ALL).toBe("all");
  });

  it("normalizes the ?rq_status= query (default pending; invalid -> pending; all kept)", () => {
    expect(quotaRequestStatusFromQuery(undefined)).toBe("pending");
    expect(quotaRequestStatusFromQuery("")).toBe("pending");
    expect(quotaRequestStatusFromQuery("pending")).toBe("pending");
    expect(quotaRequestStatusFromQuery("approved")).toBe("approved");
    expect(quotaRequestStatusFromQuery("rejected")).toBe("rejected");
    expect(quotaRequestStatusFromQuery("cancelled")).toBe("cancelled");
    expect(quotaRequestStatusFromQuery("all")).toBe("all");
    expect(quotaRequestStatusFromQuery("bogus")).toBe("pending");
  });

  it("renders request display fields (amount pt, times, note, reason)", () => {
    const d: QuotaRequestDisplay = quotaRequestToDisplay(req);
    expect(d.requestedText).toBe("300.00 pt");
    expect(d.statusLabel).toBe("待审批");
    expect(d.statusTone).toBe("warning");
    expect(d.createdText).toBe("2026-12-27 10:00:00");
    expect(d.decidedText).toBe("—");
    expect(d.decisionNote).toBeNull();
    expect(d.reason).toBe("batch jobs need more budget");
    expect(d.isPending).toBe(true);

    const rejected = quotaRequestToDisplay({
      ...req,
      status: "rejected",
      decision_note: "use non-budget models",
      decided_at: "2026-12-27T03:00:00Z",
    });
    expect(rejected.statusLabel).toBe("已拒绝");
    expect(rejected.decidedText).toBe("2026-12-27 11:00:00");
    expect(rejected.decisionNote).toBe("use non-budget models");
    expect(rejected.isPending).toBe(false);
  });

  it("validates the requested amount: required, decimal up to 6 places, > 0", () => {
    expect(parseQuotaRequestAmount("300")).toEqual({ micro: 300_000_000 });
    expect(parseQuotaRequestAmount("12.5")).toEqual({ micro: 12_500_000 });
    expect(parseQuotaRequestAmount(" 0.000001 ")).toEqual({ micro: 1 });
    expect(parseQuotaRequestAmount("")).toEqual({ error: "请输入期望额度" });
    expect(parseQuotaRequestAmount("abc")).toEqual({ error: "请输入有效的数字" });
    expect(parseQuotaRequestAmount("-1")).toEqual({ error: "期望额度必须大于 0" });
    expect(parseQuotaRequestAmount("0")).toEqual({ error: "期望额度必须大于 0" });
    expect(parseQuotaRequestAmount("0.000000")).toEqual({ error: "期望额度必须大于 0" });
    expect(parseQuotaRequestAmount("1.1234567")).toEqual({ error: "最多支持 6 位小数" });
    expect(parseQuotaRequestAmount("10000000000000000")).toEqual({ error: "期望额度数值过大" });
  });

  it("validates the reason: required after trimming, at most 500 characters", () => {
    expect(QUOTA_REQUEST_REASON_MAX).toBe(500);
    expect(quotaRequestReasonError("")).toBe("请输入申请理由");
    expect(quotaRequestReasonError("   ")).toBe("请输入申请理由");
    expect(quotaRequestReasonError("ok")).toBeNull();
    expect(quotaRequestReasonError("理".repeat(500))).toBeNull();
    expect(quotaRequestReasonError("理".repeat(501))).toBe("理由不能超过 500 个字符");
    expect(validateQuotaRequestForm({ requested_pt: "300", reason: "   " })).toEqual({
      reason: "请输入申请理由",
    });
    expect(validateQuotaRequestForm({ requested_pt: "0", reason: "need more" })).toEqual({
      requested_pt: "期望额度必须大于 0",
    });
    expect(validateQuotaRequestForm({ requested_pt: "300", reason: "need more" })).toEqual({});
  });

  it("finds the caller's pending request from their history", () => {
    const cancelled: QuotaRequestItem = { ...req, request_id: "qtr_old", status: "cancelled" };
    expect(pendingQuotaRequestFor([cancelled, req])?.request_id).toBe("qtr_01ABC");
    expect(pendingQuotaRequestFor([cancelled])).toBeNull();
    expect(pendingQuotaRequestFor([])).toBeNull();
  });

  it("disables approval for the caller's own request; other members are actionable", () => {
    const admin: AdminQuotaRequestItem = {
      ...req,
      user_id: "usr_dev",
      email: "dev@example.com",
      decided_by: null,
    };
    expect(canApproveQuotaRequest(admin, "usr_admin")).toBe(true);
    expect(canApproveQuotaRequest({ ...admin, user_id: "usr_admin" }, "usr_admin")).toBe(false);
    expect(canApproveQuotaRequest({ ...admin, status: "approved" }, "usr_admin")).toBe(false);
  });

  it("builds the members quota-request list href with rq_status + rcursor", () => {
    expect(
      quotaRequestHistoryHref(
        { mq: "a@example.com", iq: "", mcursor: "mc", icursor: "ic", rq_status: "pending", rcursor: "rc" },
        { rq_status: "approved", rcursor: "" },
      ),
    ).toBe("/members?mq=a%40example.com&mcursor=mc&icursor=ic&rq_status=approved");
    expect(quotaRequestHistoryHref({ rq_status: "pending", rcursor: "rc" }, { rcursor: "" })).toBe(
      "/members?rq_status=pending",
    );
    expect(quotaRequestHistoryHref({}, {})).toBe("/members");
  });
});
