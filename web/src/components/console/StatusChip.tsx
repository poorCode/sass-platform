import { Chip } from "@heroui/react";
import type { StatusTone } from "@/lib/consoleModel";

/**
 * Small Chinese status chip used by the console tables/cards. Never wraps:
 * the chip stays on one line so narrow tables scroll horizontally instead of
 * breaking the status label (e.g. 已吊销 → 已吊 / 销).
 */
export function StatusChip({
  label,
  tone = "default",
  "data-testid": testId,
}: {
  label: string;
  tone?: StatusTone;
  "data-testid"?: string;
}) {
  return (
    <Chip
      color={tone}
      size="sm"
      variant="soft"
      data-testid={testId}
      className="whitespace-nowrap"
    >
      <Chip.Label className="whitespace-nowrap">{label}</Chip.Label>
    </Chip>
  );
}
