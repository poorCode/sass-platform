import { describe, expect, it } from "vitest";
import {
  currentOrgName,
  displayUserFromSession,
  findProject,
  initialsFor,
  normaliseProjectList,
  resolveProjectId,
  type ProjectSummary,
  type SessionResponse,
} from "./sessionModel";

const session: SessionResponse = {
  user: { id: "usr_1", email: "owner-abc@example.com", status: "active" },
  current_org: {
    id: "org_1",
    name: "Acme",
    status: "active",
    created_at: "2026-01-01T00:00:00Z",
  },
  role: "owner",
  csrf_token: "csrf-token-1",
  orgs: [
    { id: "org_1", name: "Acme", role: "owner" },
    { id: "org_2", name: "Beta", role: "viewer" },
  ],
};

describe("displayUserFromSession", () => {
  it("derives initials, display name and role label from the session", () => {
    const user = displayUserFromSession(session);
    expect(user).toEqual({ initials: "O", name: "owner-abc@example.com", role: "所有者" });
  });

  it("maps each role to its Chinese label", () => {
    expect(displayUserFromSession({ ...session, role: "admin" }).role).toBe("管理员");
    expect(displayUserFromSession({ ...session, role: "developer" }).role).toBe("开发者");
    expect(displayUserFromSession({ ...session, role: "viewer" }).role).toBe("查看者");
  });
});

describe("initialsFor", () => {
  it("uses the first alphanumeric character of the email, uppercased", () => {
    expect(initialsFor("alice@example.com")).toBe("A");
    expect(initialsFor("_bob@example.com")).toBe("B");
    expect(initialsFor("")).toBe("?");
    expect(initialsFor("   ")).toBe("?");
  });
});

describe("currentOrgName", () => {
  it("prefers the session's current org name", () => {
    expect(currentOrgName(session)).toBe("Acme");
  });

  it("falls back to the matching org summary or an em dash", () => {
    expect(
      currentOrgName({
        ...session,
        current_org: { ...session.current_org, name: "" },
      }),
    ).toBe("Acme");
    expect(
      currentOrgName({
        ...session,
        current_org: { ...session.current_org, id: "org_missing", name: "" },
        orgs: [],
      }),
    ).toBe("—");
  });
});

describe("project selection (console-ia §3)", () => {
  const projects: ProjectSummary[] = [
    { id: "prj_later", name: "Later", status: "active", created_at: "2026-02-01T00:00:00Z", updated_at: "", archived_at: null },
    { id: "prj_earliest", name: "Earliest", status: "active", created_at: "2026-01-01T00:00:00Z", updated_at: "", archived_at: null },
    { id: "prj_archived", name: "Archived", status: "archived", created_at: "2025-12-01T00:00:00Z", updated_at: "", archived_at: "2026-01-05T00:00:00Z" },
  ];

  it("uses the requested project when it is an active project", () => {
    expect(resolveProjectId(projects, "prj_later")).toBe("prj_later");
  });

  it("falls back to the earliest created active project", () => {
    expect(resolveProjectId(projects, undefined)).toBe("prj_earliest");
    expect(resolveProjectId(projects, "prj_missing")).toBe("prj_earliest");
    expect(resolveProjectId(projects, "prj_archived")).toBe("prj_earliest");
  });

  it("returns undefined when there is no active project", () => {
    expect(resolveProjectId([], undefined)).toBeUndefined();
    expect(resolveProjectId([projects[2]], "prj_archived")).toBeUndefined();
  });

  it("finds a project by id", () => {
    expect(findProject(projects, "prj_later")?.name).toBe("Later");
    expect(findProject(projects, "missing")).toBeUndefined();
  });
});

describe("normaliseProjectList", () => {
  it("extracts valid project rows and ignores malformed ones", () => {
    expect(
      normaliseProjectList({
        items: [
          { id: "prj_1", name: "One", status: "active", created_at: "2026-01-01T00:00:00Z", updated_at: "", archived_at: null },
          { id: "prj_2" },
          null,
          "oops",
        ],
        next_cursor: null,
      }),
    ).toEqual([
      {
        id: "prj_1",
        name: "One",
        status: "active",
        created_at: "2026-01-01T00:00:00Z",
        updated_at: "",
        archived_at: null,
      },
    ]);
  });

  it("degrades to an empty list for non-list payloads", () => {
    expect(normaliseProjectList(null)).toEqual([]);
    expect(normaliseProjectList({})).toEqual([]);
    expect(normaliseProjectList({ items: "nope" })).toEqual([]);
    expect(normaliseProjectList([1, 2])).toEqual([]);
  });
});
