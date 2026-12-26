import type { NextConfig } from "next";

/**
 * Same-origin BFF proxy target for `/console/api` (ADR-0016,
 * docs/architecture/console-ia.md §4). Read at config load (build/start)
 * time; defaults match the local `console-api` / `ops-api` ports.
 */
const CONSOLE_API_URL = (process.env.CONSOLE_API_URL ?? "http://127.0.0.1:8081").replace(/\/+$/, "");
const OPS_API_URL = (process.env.OPS_API_URL ?? "http://127.0.0.1:8082").replace(/\/+$/, "");

const nextConfig: NextConfig = {
  cacheComponents: true,
  partialPrefetching: true,
  // Keep `next dev` from writing managed AGENTS.md blocks into the repo.
  agentRules: false,
  experimental: {
    agentUpgrade: false,
  },
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
  // Same-origin reverse proxy: the browser only talks to the Next.js origin,
  // so the console's host-only `__Host-session` cookie and CSRF Origin check
  // work unchanged. `/ops/api/*` proxies to ops-api (IMP-16); on the public
  // console host those paths are blocked by src/proxy.ts (OPS_ALLOWED_HOSTS).
  async rewrites() {
    return [
      {
        source: "/console/api/:path*",
        destination: `${CONSOLE_API_URL}/console/api/:path*`,
      },
      {
        source: "/ops/api/:path*",
        destination: `${OPS_API_URL}/ops/api/:path*`,
      },
    ];
  },
};

export default nextConfig;
