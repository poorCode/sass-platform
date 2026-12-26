import { Chip } from "@heroui/react";
import type { StatusTone } from "@/lib/consoleModel";

/** Small Chinese status chip used by the console tables/cards. */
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
    <Chip color={tone} size="sm" variant="soft" data-testid={testId}>
      <Chip.Label>{label}</Chip.Label>
    </Chip>
  );
}
