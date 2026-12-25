import type { ReactNode } from "react";

/**
 * `/ops/*` root layout (docs/architecture/ops-console.md §2, §5): the ops
 * backoffice lives in its own route group, completely separate from the
 * tenant `(app)` shell and its session guard. Every ops page reads request
 * cookies to call `ops-api`, so navigation is dynamic (`instant = false`,
 * same convention as `(app)` / `(auth)`).
 */
export const instant = false;

export default function OpsRootLayout({ children }: { children: ReactNode }) {
  return <div className="min-h-screen bg-background">{children}</div>;
}
