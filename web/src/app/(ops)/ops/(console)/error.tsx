"use client";

import { Button, Card } from "@heroui/react";
import { OpsErrorAlert } from "@/components/ops";

/**
 * Error boundary for `(ops)` console pages: renders the error message with a
 * retry action (ops-console §5 inline error). Server fetch failures propagate
 * here from the pages' `opsPageFetch`.
 */
export default function OpsConsoleError({
  error,
  reset,
}: {
  error: Error & { digest?: string };
  reset: () => void;
}) {
  const message = error.message || "加载此页面时发生错误，请稍后重试。";
  const requestId = /^req_[0-9A-Z]{26}$/.test(error.digest ?? "") ? error.digest : null;
  return (
    <Card className="w-full">
      <Card.Header>
        <Card.Title className="text-base">页面出错了</Card.Title>
      </Card.Header>
      <Card.Content className="flex flex-col gap-3">
        <OpsErrorAlert message={message} requestId={requestId} />
        <div>
          <Button size="sm" onPress={reset}>
            重试
          </Button>
        </div>
      </Card.Content>
    </Card>
  );
}
