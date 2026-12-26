"use client";

import { useState, type FormEvent } from "react";
import { useRouter } from "next/navigation";
import { Button } from "@heroui/react";
import { FormField } from "@/components/ui";
import { OpsErrorAlert } from "@/components/ops";

/**
 * Exact email search for `/ops/users`: writes `?email=` into the URL so the
 * Server Component performs the lookup. Email is required.
 */
export function UserSearchForm({ email }: { email: string }) {
  const router = useRouter();
  const [value, setValue] = useState(email);
  const [error, setError] = useState<string | null>(null);

  const onSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const trimmed = value.trim();
    if (!trimmed) {
      setError("请输入要搜索的邮箱");
      return;
    }
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed)) {
      setError("请输入有效的邮箱地址");
      return;
    }
    setError(null);
    router.push(`/ops/users?email=${encodeURIComponent(trimmed)}`);
  };

  return (
    <form
      noValidate
      role="search"
      aria-label="搜索用户"
      onSubmit={onSubmit}
      className="flex flex-wrap items-end gap-3 rounded-2xl bg-surface p-3"
    >
      <FormField
        label="邮箱（精确匹配）"
        name="email"
        type="email"
        placeholder="user@example.com"
        value={value}
        onValueChange={(next) => {
          setValue(next);
          if (error) setError(null);
        }}
        isRequired
        className="w-[320px] max-w-full"
      />
      <Button type="submit" size="sm">
        搜索
      </Button>
      {error ? <OpsErrorAlert message={error} className="w-full" /> : null}
    </form>
  );
}
