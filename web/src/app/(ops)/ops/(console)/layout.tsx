import type { ReactNode } from "react";
import { OpsSessionProvider, OpsTopBar } from "@/components/ops";
import { requireOpsSession } from "@/lib/opsSession";

export const instant = false;

/**
 * `(ops)` console layout (docs/architecture/ops-console.md §5): guards every
 * `/ops/**` page except `/ops/login` by calling `GET /ops/api/session` on the
 * server (401 with no session → redirect to `/ops/login`), then renders the
 * minimal top bar (brand + nav + current ops user + logout) and a session
 * provider carrying the CSRF token. No tenant AppShell or sidebar.
 */
export default async function OpsConsoleLayout({ children }: { children: ReactNode }) {
  const session = await requireOpsSession();
  return (
    <OpsSessionProvider session={session}>
      <div className="flex min-h-screen flex-col">
        <OpsTopBar />
        <main
          role="main"
          aria-label="运维页面内容"
          className="mx-auto flex w-full max-w-7xl flex-1 flex-col gap-4 px-4 pt-5 pb-10 md:px-6"
        >
          {children}
        </main>
      </div>
    </OpsSessionProvider>
  );
}
