/**
 * Support entry for the console shell (docs/operations/observability.md §7.4):
 * the sidebar footer renders 「需要帮助？」 from the build/runtime env
 * `SUPPORT_EMAIL` (mailto: with a pre-filled subject) or `SUPPORT_LINK`
 * (external support page). The Helm web Deployment injects both from
 * `config.supportEmail` / `config.supportLink`; when neither is set (local
 * dev, Vitest, E2E) the entry is hidden.
 */

export type SupportConfig = {
  email?: string;
  link?: string;
};

/** Reads the support configuration from env variables (trimmed; empty = unset). */
export function resolveSupportConfig(
  env: Record<string, string | undefined> = process.env,
): SupportConfig {
  const email = env.SUPPORT_EMAIL?.trim() ?? "";
  const link = env.SUPPORT_LINK?.trim() ?? "";
  const out: SupportConfig = {};
  if (email) out.email = email;
  if (link) out.link = link;
  return out;
}

/** Whether a 「需要帮助？」 entry should be rendered. */
export function hasSupportEntry(config: SupportConfig | undefined): boolean {
  return Boolean(config && (config.email || config.link));
}

/**
 * Builds the `mailto:` href with a pre-filled subject that includes the
 * optional request id (observability.md §7.4: 「mailto: 带预填主题含 request id」).
 */
export function buildSupportMailto(email: string, requestId?: string): string {
  const clean = requestId?.trim();
  const subject = clean ? `需要帮助？request_id=${clean}` : "需要帮助？";
  return `mailto:${email}?subject=${encodeURIComponent(subject)}`;
}

/** Resolves the href and target for the support entry (email wins over link). */
export function supportHref(
  config: SupportConfig | undefined,
  requestId?: string,
): { href: string; external: boolean } | null {
  if (!config) return null;
  if (config.email) {
    return { href: buildSupportMailto(config.email, requestId), external: false };
  }
  if (config.link) {
    return { href: config.link, external: true };
  }
  return null;
}
