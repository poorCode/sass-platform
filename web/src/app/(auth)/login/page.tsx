import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { LoginForm } from "./LoginForm";
import { optionalSession } from "@/lib/session";

export const metadata: Metadata = {
  title: "登录",
};

type LoginPageProps = {
  searchParams: Promise<{ next?: string | string[] }>;
};

/**
 * `/login` (docs/architecture/console-ia.md §5.8): already logged-in visitors
 * are redirected to `/`; the form itself is a Client Component.
 */
export default async function LoginPage({ searchParams }: LoginPageProps) {
  const session = await optionalSession();
  if (session) {
    redirect("/");
  }
  const params = await searchParams;
  const rawNext = Array.isArray(params.next) ? params.next[0] : params.next;
  // Only allow same-origin paths as the post-login destination.
  const next = rawNext && rawNext.startsWith("/") && !rawNext.startsWith("//") ? rawNext : null;
  return <LoginForm next={next} />;
}
