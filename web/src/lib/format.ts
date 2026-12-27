/**
 * Pure display formatters shared by console pages (T-WEB-01): token counts,
 * timestamps (rendered in Asia/Shanghai so server and client output match),
 * durations, integer micro-unit money amounts and role labels.
 */

const EM_DASH = "—";
const DEFAULT_TIME_ZONE = "Asia/Shanghai";

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

function toDate(value: string | Date | null | undefined): Date | null {
  if (value === null || value === undefined || value === "") return null;
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** Formats an integer token count with thousands separators (e.g. 1,234,567). */
export function formatTokens(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return EM_DASH;
  const rounded = Math.round(value);
  const sign = rounded < 0 ? "-" : "";
  const digits = Math.abs(rounded).toString();
  let out = "";
  for (let i = 0; i < digits.length; i++) {
    if (i > 0 && (digits.length - i) % 3 === 0) out += ",";
    out += digits[i];
  }
  return sign + out;
}

type ZonedParts = {
  year: number;
  month: number;
  day: number;
  hour: number;
  minute: number;
  second: number;
};

function zonedParts(date: Date, timeZone: string): ZonedParts {
  const dtf = new Intl.DateTimeFormat("en-CA", {
    timeZone,
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
  });
  const parts: Record<string, string> = {};
  for (const part of dtf.formatToParts(date)) {
    if (part.type !== "literal") parts[part.type] = part.value;
  }
  return {
    year: Number(parts.year),
    month: Number(parts.month),
    day: Number(parts.day),
    hour: Number(parts.hour),
    minute: Number(parts.minute),
    second: Number(parts.second),
  };
}

/** Formats a timestamp as `YYYY-MM-DD HH:mm:ss` in Asia/Shanghai (or `—`). */
export function formatTime(
  value: string | Date | null | undefined,
  timeZone = DEFAULT_TIME_ZONE,
): string {
  const date = toDate(value);
  if (!date) return EM_DASH;
  const p = zonedParts(date, timeZone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)} ${pad2(p.hour)}:${pad2(p.minute)}:${pad2(p.second)}`;
}

/** Formats a timestamp as `YYYY-MM-DD` in Asia/Shanghai (or `—`). */
export function formatDate(
  value: string | Date | null | undefined,
  timeZone = DEFAULT_TIME_ZONE,
): string {
  const date = toDate(value);
  if (!date) return EM_DASH;
  const p = zonedParts(date, timeZone);
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}`;
}

/** Formats a millisecond duration: `12ms`, `1.5s`, `12.35s`, `1m 15s`. */
export function formatDuration(ms: number | null | undefined): string {
  if (ms === null || ms === undefined || !Number.isFinite(ms) || ms < 0) return EM_DASH;
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const seconds = ms / 1000;
  if (seconds < 60) {
    const rounded = Math.round(seconds * 100) / 100;
    return `${Number.isInteger(rounded) ? rounded.toFixed(0) : String(rounded)}s`;
  }
  const totalSeconds = Math.round(seconds);
  const minutes = Math.floor(totalSeconds / 60);
  const rest = totalSeconds % 60;
  return `${minutes}m ${rest}s`;
}

/**
 * Formats an integer micro-unit amount as US dollars: 1 USD = 1,000,000
 * micro-units (docs/data/model-catalog.md §2). Keeps up to six decimals for
 * sub-cent amounts (e.g. $0.0025).
 */
export function formatMoney(microUnits: number | null | undefined): string {
  if (microUnits === null || microUnits === undefined || !Number.isFinite(microUnits)) {
    return EM_DASH;
  }
  const negative = microUnits < 0;
  const abs = Math.abs(Math.round(microUnits));
  let whole = Math.floor(abs / 1_000_000);
  const fracMicro = abs % 1_000_000;
  let frac: string;
  if (fracMicro >= 10_000) {
    // At least one cent: round half up to 2 decimals (carrying into dollars).
    const cents = Math.floor((fracMicro + 5_000) / 10_000);
    if (cents === 100) {
      whole += 1;
      frac = "00";
    } else {
      frac = String(cents).padStart(2, "0");
    }
  } else {
    // Sub-cent amount: keep up to six decimals (trimmed to at least 2).
    frac = fracMicro.toString().padStart(6, "0").replace(/0+$/, "");
    if (frac.length < 2) frac = frac.padEnd(2, "0");
  }
  const wholeStr = whole.toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return `${negative ? "-" : ""}$${wholeStr}.${frac}`;
}

/** Formats a 0..1 ratio as a percentage (e.g. 0.0123 → "1.2%"). */
export function formatPercent(
  ratio: number | null | undefined,
  digits = 1,
): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return EM_DASH;
  return `${(ratio * 100).toFixed(digits)}%`;
}

/**
 * Formats an integer micro-pt amount as pt (1 pt = 1 USD = 1,000,000
 * micro-pt; documents/adr/0023): 2 to 6 decimals, trailing zeros trimmed
 * below the 2nd decimal (e.g. 1.50, 0.375, 1.234567).
 */
export function formatPt(microPt: number | null | undefined): string {
  if (microPt === null || microPt === undefined || !Number.isFinite(microPt)) {
    return EM_DASH;
  }
  const negative = microPt < 0;
  const abs = Math.abs(Math.round(microPt));
  const whole = Math.floor(abs / 1_000_000);
  let frac = (abs % 1_000_000).toString().padStart(6, "0").replace(/0+$/, "");
  if (frac.length < 2) frac = frac.padEnd(2, "0");
  const wholeStr = whole.toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return `${negative ? "-" : ""}${wholeStr}.${frac}`;
}

/** Formats an integer micro-unit pt multiplier as a 6-decimal number (1_000_000 → 1.000000). */
export function formatMultiplier(multiplierMicro: number | null | undefined): string {
  if (multiplierMicro === null || multiplierMicro === undefined || !Number.isFinite(multiplierMicro)) {
    return EM_DASH;
  }
  const negative = multiplierMicro < 0;
  const abs = Math.abs(Math.round(multiplierMicro));
  const whole = Math.floor(abs / 1_000_000);
  const frac = (abs % 1_000_000).toString().padStart(6, "0");
  return `${negative ? "-" : ""}${whole}.${frac}`;
}

const ROLE_LABELS: Record<string, string> = {
  owner: "所有者",
  admin: "管理员",
  developer: "开发者",
  viewer: "查看者",
};

/** Maps an organization role to its Chinese label (raw value when unknown). */
export function formatRole(role: string | null | undefined): string {
  if (!role) return EM_DASH;
  return ROLE_LABELS[role] ?? role;
}
