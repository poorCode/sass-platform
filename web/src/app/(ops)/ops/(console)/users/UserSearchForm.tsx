"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { SearchCapsule } from "@/components/ui";

/**
 * Exact email search for `/ops/users` (console-ia §7「列表交互约定」): a
 * search capsule that commits on Enter (email is required and validated
 * client-side) and writes `?email=` into the URL so the Server Component
 * performs the lookup. The clear button (×) returns to the empty state.
 */
export function UserSearchForm({ email }: { email: string }) {
  const router = useRouter();
  const [error, setError] = useState<string | null>(null);

  const onSubmit = (value: string) => {
    if (!value) {
      setError("请输入要搜索的邮箱");
      return;
    }
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value)) {
      setError("请输入有效的邮箱地址");
      return;
    }
    setError(null);
    router.replace(`/ops/users?email=${encodeURIComponent(value)}`);
  };

  return (
    <div role="search" aria-label="搜索用户" className="flex flex-wrap items-center gap-2">
      <SearchCapsule
        label="邮箱（精确匹配）"
        placeholder="user@example.com"
        value={email}
        mode="enter"
        onCommit={onSubmit}
        onClear={() => {
          setError(null);
          router.replace("/ops/users");
        }}
        error={error}
        inputClassName="w-[320px] max-w-full"
      />
    </div>
  );
}
