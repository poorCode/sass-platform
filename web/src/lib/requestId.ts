/**
 * Client-side `x-request-id` generation for Server Component fetches
 * (ADR-0017: `request_id` is `req_` + ULID, never sampled). The BFF forwards
 * a freshly generated id on each upstream `/console/api` request so console
 * logs and the UI can correlate.
 */

const CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const ULID_LENGTH = 26;
const REQUEST_ID_RE = /^req_[0-9A-HJKMNP-TV-Z]{26}$/;

function encodeTime(ms: number, length: number): string {
  let out = "";
  let value = Math.max(0, Math.floor(ms));
  for (let i = 0; i < length; i++) {
    out = CROCKFORD[value % 32] + out;
    value = Math.floor(value / 32);
  }
  return out;
}

function encodeRandom(length: number, random: () => number): string {
  let out = "";
  for (let i = 0; i < length; i++) {
    out += CROCKFORD[Math.floor(random() * 32) % 32];
  }
  return out;
}

/**
 * Generates a `req_` + 26-character ULID. `now` and `random` are injectable
 * for deterministic tests; production calls use the clock and `Math.random`.
 */
export function newRequestId(
  now?: number,
  random: () => number = Math.random,
): string {
  // Resolved inside the body (not as a default parameter) so calling this from
  // a Client Component render does not trigger Next.js's unstable Date.now()
  // prerender check; it is only invoked from event handlers / server code.
  const time = now ?? Date.now();
  return `req_${encodeTime(time, 10)}${encodeRandom(ULID_LENGTH - 10, random)}`;
}

export function isRequestId(value: string): boolean {
  return REQUEST_ID_RE.test(value);
}
