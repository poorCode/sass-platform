import type { ReactNode } from "react";

export const instant = false;

/**
 * `(auth)` route group layout: no AppShell (docs/architecture/console-ia.md
 * §2.1). Centred card column on the light background; the individual pages
 * render their own headings and forms.
 */
export default function AuthLayout({ children }: { children: ReactNode }) {
  return (
    <main
      role="main"
      aria-label="认证"
      className="flex min-h-screen flex-col items-center justify-center gap-6 px-5 py-10"
    >
      <div className="flex flex-col items-center gap-2 text-center">
        <div className="flex size-10 items-center justify-center rounded-2xl bg-accent text-sm font-semibold text-accent-foreground">
          模
        </div>
        <span className="text-sm font-medium text-muted">模型开放平台</span>
      </div>
      <div className="w-full max-w-[400px]">{children}</div>
    </main>
  );
}
