/**
 * Pure presentation helpers for the `/personal` 个人额度 page
 * (docs/architecture/console-ia.md §5.9, docs/api/console-api.md §2.9):
 * Personal API Key mask/label/display derivation plus empty-state decisions.
 * Kept free of React/Next imports so it is unit-tested by Vitest (T-WEB-01).
 */
import { formatTime } from "./format";
import type { StatusTone } from "./consoleModel";
import type { PersonalAPIKeyItem } from "./consoleTypes";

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
