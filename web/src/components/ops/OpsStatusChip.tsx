import { Chip } from "@heroui/react";
import type { StatusTone } from "@/lib/opsModel";

/** Status chip for ops tables/cards (Chinese label, tone from opsModel). */
export function OpsStatusChip({
  label,
  tone = "default",
}: {
  label: string;
  tone?: StatusTone;
}) {
  return (
    <Chip color={tone} size="sm" variant="soft">
      <Chip.Label>{label}</Chip.Label>
    </Chip>
  );
}
