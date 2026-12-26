"use client";

import { useState } from "react";
import { Button, Popover, ToggleButton, ToggleButtonGroup } from "@heroui/react";
import { capsuleLabel } from "@/lib/consoleModel";
import { CalendarIcon } from "@/components/icons";
import { capsuleTriggerClassName } from "./FilterCapsule";
import { DateRangeField } from "./DateRangeField";

export type TimeRangePreset = { value: string; label: string };

export type TimeRangeCapsuleProps = {
  /** Accessible name of the trigger button. */
  ariaLabel: string;
  /** Preset ranges shown at the top of the popover. */
  presets: readonly TimeRangePreset[];
  /** Current preset value, or "custom". */
  range: string;
  /** Current UTC bounds (for the custom fields). */
  from: string;
  to: string;
  /** Applies a preset (capsule closes). */
  onPreset: (value: string) => void;
  /** Applies custom UTC bounds (the popover stays open on validation error). */
  onCustom: (range: { from: string; to: string }) => string | null;
};

/**
 * Time range filter capsule (docs/architecture/console-ia.md §7
 * 「列表交互约定」): calendar + name when the default preset is active, or
 * "时间范围：近 7 天" / "时间范围：自定义" in accent text otherwise. The
 * popover holds the preset `ToggleButtonGroup` (applied immediately) and the
 * HeroUI `DateRangePicker` for a custom UTC range with an「应用」button.
 */
export function TimeRangeCapsule({
  ariaLabel,
  presets,
  range,
  from,
  to,
  onPreset,
  onCustom,
}: TimeRangeCapsuleProps) {
  const [open, setOpen] = useState(false);
  const [draftFrom, setDraftFrom] = useState(from);
  const [draftTo, setDraftTo] = useState(to);
  const [error, setError] = useState<string | null>(null);

  const isCustom = range === "custom";
  const preset = presets.find((p) => p.value === range);
  // The first preset (24h) is the default view, not a filter.
  const active = isCustom || range !== presets[0]?.value;
  const text = active
    ? capsuleLabel("时间范围", isCustom ? "自定义" : (preset?.label ?? ""))
    : "时间范围";

  const onOpenChange = (next: boolean) => {
    if (next) {
      // (Re)seed the custom fields from the URL when the popover opens.
      setDraftFrom(from);
      setDraftTo(to);
      setError(null);
    }
    setOpen(next);
  };

  return (
    <Popover isOpen={open} onOpenChange={onOpenChange}>
      <Button
        aria-label={ariaLabel}
        variant="tertiary"
        size="sm"
        className={capsuleTriggerClassName(active)}
      >
        <CalendarIcon className="size-4 text-accent" />
        <span className="text-sm font-medium">{text}</span>
      </Button>
      <Popover.Content placement="bottom start" className="w-[360px] max-w-[92vw]">
        <Popover.Dialog aria-label={ariaLabel} className="flex flex-col gap-3">
          <ToggleButtonGroup
            isDetached
            selectionMode="single"
            aria-label="快捷时间范围"
            selectedKeys={preset ? [preset.value] : []}
            onSelectionChange={(keys) => {
              const next = Array.from(keys)[0];
              if (next === undefined) return;
              onPreset(String(next));
              setOpen(false);
            }}
          >
            {presets.map((option) => (
              <ToggleButton key={option.value} id={option.value} size="sm">
                {option.label}
              </ToggleButton>
            ))}
          </ToggleButtonGroup>
          <div className="flex flex-col gap-2 border-t border-separator pt-3">
            <span className="text-xs font-medium text-muted">自定义时间范围</span>
            <DateRangeField
              startLabel="开始时间"
              endLabel="结束时间"
              calendarLabel="选择自定义时间范围"
              from={draftFrom}
              to={draftTo}
              onChange={({ from: nextFrom, to: nextTo }) => {
                setDraftFrom(nextFrom);
                setDraftTo(nextTo);
                if (error) setError(null);
              }}
              error={error}
            />
          </div>
          <div className="flex justify-end gap-2">
            <Button
              size="sm"
              variant="ghost"
              onPress={() => {
                setOpen(false);
              }}
            >
              取消
            </Button>
            <Button
              size="sm"
              onPress={() => {
                const failure = onCustom({ from: draftFrom, to: draftTo });
                if (failure) {
                  setError(failure);
                  return;
                }
                setError(null);
                setOpen(false);
              }}
            >
              应用
            </Button>
          </div>
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  );
}
