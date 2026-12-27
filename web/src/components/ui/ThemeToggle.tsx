"use client";

import { useSyncExternalStore } from "react";
import { Button, cn } from "@heroui/react";
import { useTheme } from "next-themes";
import { MoonIcon, SunIcon } from "@/components/icons";

function subscribeNoop() {
  return () => {};
}

/**
 * Light / dark theme toggle (docs/architecture/console-ia.md §8). The active
 * theme is owned by next-themes (`class` + `data-theme` on <html>, defaulting
 * to the OS preference and persisted in localStorage). The icon is resolved
 * after mount so the server-rendered HTML stays deterministic.
 */
export function ThemeToggle({ className }: { className?: string }) {
  const { resolvedTheme, setTheme } = useTheme();
  // false during SSR/prerender and the hydration pass; true once mounted.
  const mounted = useSyncExternalStore(subscribeNoop, () => true, () => false);
  const isDark = mounted && resolvedTheme === "dark";

  return (
    <Button
      isIconOnly
      size="sm"
      variant="ghost"
      aria-label="切换主题"
      className={cn("shrink-0 [&>svg]:size-4", className)}
      onPress={() => setTheme(isDark ? "light" : "dark")}
    >
      {isDark ? <SunIcon /> : <MoonIcon />}
    </Button>
  );
}
