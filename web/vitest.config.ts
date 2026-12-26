import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";

export default defineConfig({
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  test: {
    environment: "node",
    include: ["src/**/*.test.ts", "src/**/*.test.tsx"],
    coverage: {
      provider: "v8",
      reporter: ["text", "text-summary"],
      include: ["src/lib/**/*.{ts,tsx}"],
      // session.ts / opsSession.ts are Next.js server-only plumbing
      // (next/headers, next/cache io()) exercised through the E2E session-guard
      // and ops specs, not Vitest.
      exclude: ["src/lib/**/*.test.{ts,tsx}", "src/lib/session.ts", "src/lib/opsSession.ts"],
    },
  },
});
