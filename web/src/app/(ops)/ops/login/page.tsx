import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { OpsLoginForm } from "./OpsLoginForm";
import { optionalOpsSession } from "@/lib/opsSession";

export const metadata: Metadata = {
  title: "运维登录",
};

// Request-time page: the ops session cookie is read on every request, so
// navigation blocks. A layout's `instant = false` does not cover child pages;
// opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/ops/login` (docs/architecture/ops-console.md §5): minimal card without
 * the console shell. Already logged-in ops users are redirected to `/ops`.
 */
export default async function OpsLoginPage() {
  const session = await optionalOpsSession();
  if (session) {
    redirect("/ops");
  }
  return (
    <main
      role="main"
      aria-label="运维登录"
      className="flex min-h-screen flex-col items-center justify-center gap-6 px-5 py-10"
    >
      <div className="flex flex-col items-center gap-2 text-center">
        <div className="flex size-10 items-center justify-center rounded-2xl bg-foreground text-sm font-semibold text-surface">
          运
        </div>
        <span className="text-sm font-medium text-muted">模型开放平台 · 运维后台</span>
      </div>
      <div className="w-full max-w-[400px]">
        <OpsLoginForm />
      </div>
    </main>
  );
}
