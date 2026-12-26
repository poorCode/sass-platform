"use client";

import { useRouter } from "next/navigation";
import { Button, type ButtonProps } from "@heroui/react";

/**
 * Retry button for inline error cards: re-runs the Server Component fetch by
 * refreshing the current route (console-ia §7: 错误内联卡 + 重试).
 */
export function RetryButton({
  children = "重试",
  ...props
}: Omit<ButtonProps, "onPress" | "children"> & { children?: React.ReactNode }) {
  const router = useRouter();
  return (
    <Button {...props} size={props.size ?? "sm"} onPress={() => router.refresh()}>
      {children}
    </Button>
  );
}
