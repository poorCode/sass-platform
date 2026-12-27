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
