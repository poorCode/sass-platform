import { NextResponse, type NextRequest } from "next/server";
import { isOpsHostAllowed } from "@/lib/opsHost";

/**
 * `/ops` host guard (docs/operations/deployment.md §9): the ops backoffice is
 * served only on the internal `ops.<domain>` host; a request for `/ops` or
 * `/ops/api/*` on any other host (e.g. the public `console.<domain>`) must
 * return 404. This runs before the next.config.ts `/ops/api` rewrite.
 *
 * `OPS_ALLOWED_HOSTS` (comma-separated) is injected by Helm in staging/prod;
 * when unset (local dev / E2E, where console and ops share 127.0.0.1:3000)
 * every host is allowed.
 */
export function proxy(request: NextRequest) {
  const host = request.headers.get("host") ?? request.nextUrl.host;
  if (!isOpsHostAllowed(host, process.env.OPS_ALLOWED_HOSTS)) {
    // Rewrite to a path that has no route: Next renders its 404 page with a
    // 404 status without exposing the ops app shell or API proxy.
    return NextResponse.rewrite(new URL("/ops-unavailable", request.url));
  }
  return NextResponse.next();
}

export const config = {
  matcher: ["/ops", "/ops/:path*"],
};
