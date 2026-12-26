"use client";

import { useState } from "react";
import { Button, Popover } from "@heroui/react";
import { capsuleLabel } from "@/lib/consoleModel";
import { CalendarIcon } from "@/components/icons";
import { DateRangeField } from "./DateRangeField";

export type TimeRangePreset = { value: string; label: string };

export type TimeRangeCapsuleProps = {
  /** Filter name shown in the capsule (default "时间范围"). */
  name?: string;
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
 * 「列表交互约定」): calendar + name / "时间范围：近 7 天" or "时间范围：自定义".
 * The popover holds the preset list (applied immediately) and the HeroUI
 * `DateRangePicker` for a custom UTC range with an「应用」button.
 */
export function TimeRangeCapsule({
  name = "时间范围",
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
  const text = capsuleLabel(name, isCustom ? "自定义" : (preset?.label ?? ""));
  const active = isCustom || !preset || range !== presets[0]?.value;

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
        className={
          active
            ? "h-9 rounded-full bg-default px-3 text-accent [&>svg]:size-4"
            : "h-9 rounded-full bg-default px-3 text-foreground [&>svg]:size-4"
        }
      >
        <CalendarIcon className="size-4 text-accent" />
        <span className="text-sm font-medium">{text}</span>
      </Button>
      <Popover.Content placement="bottom start" className="w-[360px] max-w-[92vw]">
        <Popover.Dialog aria-label={ariaLabel} className="flex flex-col gap-3">
          <div className="flex flex-wrap gap-1.5" role="group" aria-label="快捷时间范围">
            {presets.map((option) => {
              const selected = range === option.value;
              return (
                <button
                  key={option.value}
                  type="button"
                  aria-pressed={selected}
                  onClick={() => {
                    onPreset(option.value);
                    setOpen(false);
                  }}
                  className={
                    selected
                      ? "h-8 rounded-full bg-default px-3 text-sm font-medium text-accent"
                      : "h-8 rounded-full px-3 text-sm font-medium text-foreground hover:bg-default"
                  }
                >
                  {option.label}
                </button>
              );
            })}
          </div>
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
