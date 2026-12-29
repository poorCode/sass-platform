import { describe, expect, it } from "vitest";
import {
  CONSOLE_LIST_LIMIT,
  OVERVIEW_RANGES,
  USAGE_RANGES,
  buildCallRecordsQuery,
  buildUsageQuery,
  canManageInvitations,
  canManageOrg,
  canManageOwner,
  canManageProjects,
  canWriteKeys,
  canSeeLastLogin,
  keyStatusLabel,
  keyStatusTone,
  invitationStatusLabel,
  maskApiKey,
  memberStatusLabel,
  projectStatusLabel,
  resolveExportStatus,
  usageTotals,
  usageNoteLabel,
  validateCreateKeyForm,
  validateCreateProjectName,
  validateInviteForm,
  validateOrgName,
  validateRename,
  buildUsageSeries,
  rankUsageByModel,
  memberRoleOptions,
  isUnauthorized,
  isForbidden,
  consoleActionError,
  buildTroubleshootingText,
  capsuleLabel,
  buildLogsClearQuery,
} from "./consoleModel";
import { resolveLogsRange, resolveUsageRange, validateDateRange } from "./rangeParams";
import { ApiError } from "./errors";

describe("RBAC button visibility (console-api.md §3, console-ia §7)", () => {
  it("API Key writes: owner/admin/developer allowed, viewer denied", () => {
    expect(canWriteKeys("owner")).toBe(true);
    expect(canWriteKeys("admin")).toBe(true);
    expect(canWriteKeys("developer")).toBe(true);
    expect(canWriteKeys("viewer")).toBe(false);
    expect(canWriteKeys("")).toBe(false);
  });

  it("project management: owner/admin only", () => {
    expect(canManageProjects("owner")).toBe(true);
    expect(canManageProjects("admin")).toBe(true);
    expect(canManageProjects("developer")).toBe(false);
    expect(canManageProjects("viewer")).toBe(false);
  });

  it("members/invitations/org: owner/admin only; Owner-role changes: owner only", () => {
    expect(canManageInvitations("admin")).toBe(true);
    expect(canManageInvitations("developer")).toBe(false);
    expect(canManageOrg("admin")).toBe(true);
    expect(canManageOrg("viewer")).toBe(false);
    expect(canManageOwner("owner")).toBe(true);
    expect(canManageOwner("admin")).toBe(false);
  });

  it("last_login_at visibility: owner/admin only", () => {
    expect(canSeeLastLogin("owner")).toBe(true);
    expect(canSeeLastLogin("admin")).toBe(true);
    expect(canSeeLastLogin("developer")).toBe(false);
    expect(canSeeLastLogin("viewer")).toBe(false);
  });

  it("member role options: only owner can grant/revoke the owner role", () => {
    expect(memberRoleOptions("owner")).toEqual(["owner", "admin", "developer", "viewer"]);
    expect(memberRoleOptions("admin")).toEqual(["admin", "developer", "viewer"]);
  });
});

describe("labels and tones", () => {
  it("maps key statuses to Chinese labels and tones", () => {
    expect(keyStatusLabel("active")).toBe("启用中");
    expect(keyStatusLabel("disabled")).toBe("已禁用");
    expect(keyStatusLabel("revoked")).toBe("已吊销");
    expect(keyStatusTone("active")).toBe("success");
    expect(keyStatusTone("disabled")).toBe("warning");
    expect(keyStatusTone("revoked")).toBe("danger");
  });

  it("maps project, member and invitation statuses", () => {
    expect(projectStatusLabel("active")).toBe("活跃");
    expect(projectStatusLabel("archived")).toBe("已归档");
    expect(memberStatusLabel("active")).toBe("正常");
    expect(invitationStatusLabel("pending")).toBe("待接受");
    expect(invitationStatusLabel("accepted")).toBe("已接受");
    expect(invitationStatusLabel("revoked")).toBe("已撤销");
    expect(invitationStatusLabel("expired")).toBe("已过期");
  });

  it("masks an API key as sk-…xxxx", () => {
    expect(maskApiKey("ab12")).toBe("sk-…ab12");
  });

  it("explains usage_note values in Chinese", () => {
    expect(usageNoteLabel("preflight_rejected")).toContain("未调用上游");
    expect(usageNoteLabel("usage_missing_interrupted")).toContain("估算");
    expect(usageNoteLabel(null)).toBeNull();
    expect(usageNoteLabel("something_else")).toBe("something_else");
  });
});

describe("validation", () => {
  it("create key: name required; expiry optional, must be in the future and ≤ 1 year", () => {
    const now = new Date("2026-06-01T00:00:00Z");
    expect(validateCreateKeyForm({ name: "", expiresAt: "" }, now)).toEqual({
      name: "请输入 Key 名称",
    });
    expect(validateCreateKeyForm({ name: "ci", expiresAt: "" }, now)).toEqual({});
    expect(validateCreateKeyForm({ name: "ci", expiresAt: "2026-05-01T00:00:00Z" }, now).expiresAt).toContain(
      "晚于当前时间",
    );
    expect(
      validateCreateKeyForm({ name: "ci", expiresAt: "2027-08-01T00:00:00Z" }, now).expiresAt,
    ).toContain("1 年");
    expect(validateCreateKeyForm({ name: "ci", expiresAt: "not-a-date" }, now).expiresAt).toContain(
      "有效",
    );
    expect(validateCreateKeyForm({ name: "ci", expiresAt: "2026-12-31T00:00:00Z" }, now)).toEqual({});
  });

  it("project / org / invite name validation", () => {
    expect(validateCreateProjectName("")).toBe("请输入项目名称");
    expect(validateCreateProjectName("  ")).toBe("请输入项目名称");
    expect(validateCreateProjectName("a".repeat(65))).toContain("最多");
    expect(validateCreateProjectName("生产环境")).toBeNull();
    expect(validateRename("", "项目")).toBe("请输入项目名称");
    expect(validateOrgName("")).toBe("请输入组织名称");
    expect(validateOrgName("Acme")).toBeNull();
  });

  it("invite form: email format + role required", () => {
    expect(validateInviteForm({ email: "", role: "developer" }).email).toBe("请输入邮箱");
    expect(validateInviteForm({ email: "nope", role: "developer" }).email).toContain("有效");
    expect(validateInviteForm({ email: "a@b.co", role: "" }).role).toBe("请选择角色");
    expect(validateInviteForm({ email: "a@b.co", role: "developer" })).toEqual({});
  });
});

describe("usage range and query builders", () => {
  const now = new Date("2026-06-15T12:00:00Z");

  it("exposes the range presets for overview (24h/7d/30d) and usage (24h/7d/30d/90d/custom)", () => {
    expect(OVERVIEW_RANGES).toEqual(["24h", "7d", "30d"]);
    expect(USAGE_RANGES.map((r) => r.value)).toEqual(["24h", "7d", "30d", "90d", "custom"]);
  });

  it("resolves a preset usage range to RFC 3339 UTC from/to", () => {
    expect(resolveUsageRange("7d", "", "", now)).toEqual({
      range: "7d",
      from: "2026-06-08T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
    expect(resolveUsageRange("24h", "", "", now).from).toBe("2026-06-14T12:00:00Z");
    expect(resolveUsageRange("30d", "", "", now).from).toBe("2026-05-16T12:00:00Z");
    expect(resolveUsageRange("90d", "", "", now).from).toBe("2026-03-17T12:00:00Z");
  });

  it("resolves an unknown usage range to the default 7d and keeps custom from/to", () => {
    expect(resolveUsageRange("30d", "", "", now).range).toBe("30d");
    expect(resolveUsageRange("bogus", "", "", now).range).toBe("7d");
    expect(resolveUsageRange("custom", "2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", now)).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
    });
    // Custom without valid bounds falls back to 7d (with its computed bounds).
    expect(resolveUsageRange("custom", "", "", now)).toEqual({
      range: "7d",
      from: "2026-06-08T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
  });

  it("builds the /usage query string dropping empty filters", () => {
    expect(
      buildUsageQuery({
        granularity: "day",
        dimension: "model",
        project: "prj_1",
        key: "",
        model: "",
        from: "2026-06-08T12:00:00Z",
        to: "2026-06-15T12:00:00Z",
      }),
    ).toBe(
      "granularity=day&dimension=model&project=prj_1&from=2026-06-08T12%3A00%3A00Z&to=2026-06-15T12%3A00%3A00Z",
    );
  });

  it("builds the /call-records query string with defaults and filters", () => {
    expect(
      buildCallRecordsQuery({
        project: "prj_1",
        status: "error",
        request_id: "req_1",
        cursor: "",
        limit: 50,
      }),
    ).toBe("project=prj_1&status=error&request_id=req_1&limit=50");
    expect(buildCallRecordsQuery({})).toBe("");
  });

  it("resolves the /logs range presets (default 24h, legacy from/to = custom)", () => {
    expect(resolveLogsRange("", "", "", now)).toEqual({
      range: "24h",
      from: "2026-06-14T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
    expect(resolveLogsRange("7d", "", "", now).range).toBe("7d");
    expect(resolveLogsRange("30d", "", "", now).range).toBe("30d");
    expect(resolveLogsRange("bogus", "", "", now).range).toBe("24h");
    expect(resolveLogsRange("custom", "2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", now)).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
    });
    expect(resolveLogsRange("custom", "", "", now).range).toBe("24h");
    // Legacy links carrying only from/to are treated as a custom range.
    expect(resolveLogsRange("", "2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", now)).toEqual({
      range: "custom",
      from: "2026-06-01T00:00:00Z",
      to: "2026-06-02T00:00:00Z",
    });
  });

  it("computes effective /logs bounds for presets", () => {
    expect(resolveLogsRange("24h", "", "", now)).toEqual({
      range: "24h",
      from: "2026-06-14T12:00:00Z",
      to: "2026-06-15T12:00:00Z",
    });
    expect(resolveLogsRange("7d", "", "", now).from).toBe("2026-06-08T12:00:00Z");
  });

  it("formats capsule labels and the /logs clear-filter query", () => {
    expect(capsuleLabel("状态", "")).toBe("状态");
    expect(capsuleLabel("状态", "已停用")).toBe("状态：已停用");
    expect(buildLogsClearQuery("prj_1")).toBe("project=prj_1");
    expect(buildLogsClearQuery("")).toBe("");
  });

  it("validates custom date ranges (both bounds, from < to, max span)", () => {
    expect(validateDateRange("2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z")).toBeNull();
    expect(validateDateRange("", "2026-06-02T00:00:00Z")).toBe("请输入有效的自定义时间范围");
    expect(validateDateRange("not-a-date", "2026-06-02T00:00:00Z")).toBe("请输入有效的自定义时间范围");
    expect(validateDateRange("2026-06-02T00:00:00Z", "2026-06-02T00:00:00Z")).toBe("开始时间必须早于结束时间");
    expect(validateDateRange("2026-06-02T00:00:00Z", "2026-06-01T00:00:00Z")).toBe("开始时间必须早于结束时间");
    expect(validateDateRange("2026-06-01T00:00:00Z", "2026-06-02T00:00:00Z", { maxDays: 366 })).toBeNull();
    expect(validateDateRange("2024-01-01T00:00:00Z", "2026-06-01T00:00:00Z", { maxDays: 366 })).toBe(
      "时间范围最长为 366 天",
    );
  });
});

describe("usage aggregation helpers", () => {
  const buckets = [
    { bucket_start: "2026-06-14T00:00:00Z", dimension_value: "gpt-x", model_id: "mdl_a", project_id: "prj_1", api_key_id: "key_1", requests: 10, input_tokens: 1000, output_tokens: 500, cache_read_tokens: 200, total_tokens: 1700, interrupted_requests: 0, estimated_events: 0 },
    { bucket_start: "2026-06-14T00:00:00Z", dimension_value: "claude-x", model_id: "mdl_b", project_id: "prj_1", api_key_id: "key_1", requests: 4, input_tokens: 900, output_tokens: 300, cache_read_tokens: 0, total_tokens: 1200, interrupted_requests: 0, estimated_events: 0 },
    { bucket_start: "2026-06-15T00:00:00Z", dimension_value: "gpt-x", model_id: "mdl_a", project_id: "prj_1", api_key_id: "key_1", requests: 6, input_tokens: 600, output_tokens: 200, cache_read_tokens: 0, total_tokens: 800, interrupted_requests: 1, estimated_events: 1 },
  ];

  it("sums totals across buckets", () => {
    expect(usageTotals(buckets)).toEqual({
      requests: 20,
      input_tokens: 2500,
      output_tokens: 1000,
      cache_read_tokens: 200,
      total_tokens: 3700,
      interrupted_requests: 1,
      estimated_events: 1,
    });
    expect(usageTotals([])).toEqual({
      requests: 0,
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 0,
      interrupted_requests: 0,
      estimated_events: 0,
    });
  });

  it("builds a per-bucket series keyed by bucket_start", () => {
    expect(buildUsageSeries(buckets)).toEqual([
      { bucket: "2026-06-14T00:00:00Z", requests: 14, total_tokens: 2900 },
      { bucket: "2026-06-15T00:00:00Z", requests: 6, total_tokens: 800 },
    ]);
  });

  it("ranks dimensions by total_tokens desc", () => {
    expect(rankUsageByModel(buckets)).toEqual([
      { name: "gpt-x", total_tokens: 2500, requests: 16 },
      { name: "claude-x", total_tokens: 1200, requests: 4 },
    ]);
  });
});

describe("export status helpers", () => {
  it("maps export statuses to Chinese labels", () => {
    expect(resolveExportStatus("pending").label).toBe("排队中");
    expect(resolveExportStatus("running").label).toBe("生成中");
    expect(resolveExportStatus("completed").label).toBe("已完成");
    expect(resolveExportStatus("failed").label).toBe("失败");
    expect(resolveExportStatus("expired").label).toBe("已过期");
    expect(resolveExportStatus("completed").done).toBe(true);
    expect(resolveExportStatus("running").done).toBe(false);
  });
});

describe("error-class helpers", () => {
  const err = (status: number, code: string, message = "m", requestId: string | null = "req_1") =>
    new ApiError(status, { message, type: "t", param: null, code, request_id: requestId });

  it("detects 401 and 403", () => {
    expect(isUnauthorized(err(401, "unauthenticated"))).toBe(true);
    expect(isUnauthorized(err(403, "forbidden"))).toBe(false);
    expect(isForbidden(err(403, "forbidden"))).toBe(true);
    expect(isForbidden(err(403, "csrf_failed"))).toBe(true);
    expect(isForbidden(err(401, "unauthenticated"))).toBe(false);
    expect(isForbidden(new Error("x"))).toBe(false);
  });

  it("maps any thrown error to the inline error card copy", () => {
    expect(consoleActionError(err(403, "forbidden", "nope", "req_9"))).toEqual({
      message: "没有权限执行此操作",
      requestId: "req_9",
      status: 403,
    });
    expect(consoleActionError(new TypeError("Failed to fetch")).message).toBe(
      "网络异常，请检查网络连接后重试",
    );
  });
});

describe("troubleshooting copy", () => {
  it("concatenates request id, time, model and error code", () => {
    const text = buildTroubleshootingText({
      request_id: "req_1",
      recorded_at: "2026-06-01T00:00:00Z",
      model: "gpt-x",
      error_code: "rate_limit_exceeded",
    });
    expect(text).toContain("request_id: req_1");
    expect(text).toContain("model: gpt-x");
    expect(text).toContain("error_code: rate_limit_exceeded");
    expect(buildTroubleshootingText({ request_id: "req_2", recorded_at: "2026-06-01T00:00:00Z" })).toBe(
      "request_id: req_2\ntime: 2026-06-01T00:00:00Z",
    );
  });
});

describe("console list page size", () => {
  it("uses 20 rows per page (same as the ops console lists)", () => {
    expect(CONSOLE_LIST_LIMIT).toBe(20);
  });
});
