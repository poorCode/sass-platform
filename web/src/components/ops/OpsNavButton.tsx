"use client";

import type { ReactNode } from "react";
import { useRouter } from "next/navigation";
import { Button, type ButtonProps } from "@heroui/react";

/** Button-styled navigation action for Server Component headers/empty states. */
export function OpsNavButton({
  href,
  children,
  ...props
}: Omit<ButtonProps, "onPress" | "children" | "slot" | "type"> & {
  href: string;
  children: ReactNode;
}) {
  const router = useRouter();
  return (
    <Button
      {...props}
      onPress={() => {
        router.push(href);
      }}
    >
      {children}
    </Button>
  );
}
