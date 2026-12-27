import { Chip } from "@heroui/react";
import type { StatusTone } from "@/lib/opsModel";

/** Status chip for ops tables/cards (Chinese label, tone from opsModel). Never wraps. */
export function OpsStatusChip({
  label,
  tone = "default",
}: {
  label: string;
  tone?: StatusTone;
}) {
  return (
    <Chip color={tone} size="sm" variant="soft" className="whitespace-nowrap">
      <Chip.Label className="whitespace-nowrap">{label}</Chip.Label>
    </Chip>
  );
}
