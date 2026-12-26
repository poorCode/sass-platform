/**
 * Host allowlist for the `/ops` backoffice (docs/operations/deployment.md §9):
 * the ops console is served only on the internal `ops.<domain>` host; the
 * public `console.<domain>` host must return 404 for `/ops` and `/ops/api`.
 *
 * `OPS_ALLOWED_HOSTS` is a comma-separated list of allowed hostnames injected
 * by Helm for staging/prod. When unset/empty (local dev, Vitest, E2E — where
 * console and ops share `127.0.0.1:3000`) every host is allowed.
 */

/** Splits the raw `OPS_ALLOWED_HOSTS` value into lower-cased hostnames. */
export function parseAllowedOpsHosts(raw: string | undefined | null): string[] {
  if (!raw) return [];
  return raw
    .split(",")
    .map((h) => normalizeHost(h))
    .filter((h) => h.length > 0);
}

/** Lower-cases a Host header value and strips any `:port` suffix. */
export function normalizeHost(host: string): string {
  const trimmed = host.trim().toLowerCase();
  if (trimmed.startsWith("[")) {
    // Bracketed IPv6 literal, optionally followed by :port.
    const end = trimmed.indexOf("]");
    return end >= 0 ? trimmed.slice(0, end + 1) : trimmed;
  }
  const firstColon = trimmed.indexOf(":");
  const lastColon = trimmed.lastIndexOf(":");
  if (firstColon >= 0 && firstColon === lastColon) {
    return trimmed.slice(0, firstColon);
  }
  return trimmed;
}

/**
 * Returns true when `host` may serve `/ops/*` under the given raw
 * `OPS_ALLOWED_HOSTS` setting. Empty allowlist = allow all hosts.
 */
export function isOpsHostAllowed(
  host: string | null | undefined,
  allowedRaw: string | undefined | null,
): boolean {
  const allowed = parseAllowedOpsHosts(allowedRaw);
  if (allowed.length === 0) return true;
  if (!host) return false;
  return allowed.includes(normalizeHost(host));
}
