import type { Metadata } from "next";
import Link from "next/link";

export const metadata: Metadata = {
  title: { absolute: "模型开放平台" },
};

/** Root 404 page: unknown paths keep the 404 status and the default document title. */
export default function NotFound() {
  return (
    <main className="flex min-h-screen flex-col items-center justify-center gap-3 px-5 text-center">
      <p className="text-sm font-medium text-muted">404</p>
      <h1 className="text-2xl font-semibold leading-8 tracking-tight text-foreground">
        页面不存在
      </h1>
      <p className="text-sm leading-6 text-muted">
        该页面不存在，请检查地址或返回概览页。
      </p>
      <Link
        href="/"
        className="rounded-lg text-sm font-medium text-accent underline-offset-4 hover:underline"
      >
        返回概览
      </Link>
    </main>
  );
}
