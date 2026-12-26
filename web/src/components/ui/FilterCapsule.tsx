"use client";

import { Button, Dropdown, Label } from "@heroui/react";
import { capsuleLabel } from "@/lib/consoleModel";
import { FilterIcon } from "@/components/icons";

export type FilterCapsuleOption = {
  /** Item id; the "all" option uses `""`. */
  value: string;
  label: string;
};

export type FilterCapsuleProps = {
  /** Filter name shown in the capsule, e.g. "状态". */
  name: string;
  /** Accessible name of the trigger button (kept from the old Select labels). */
  ariaLabel: string;
  /** Current value ("" = no filter / all). */
  value: string;
  /** Label of the prepended "all" item, e.g. "全部状态". Omit for filters without an "all" option (e.g. granularity). */
  allLabel?: string;
  options: readonly FilterCapsuleOption[];
  onChange: (value: string) => void;
  /** Overrides the accent highlight (default: highlighted when value is set). */
  active?: boolean;
};

/** Shared trigger look of the filter / time-range capsules (active = accent text). */
export function capsuleTriggerClassName(active: boolean): string {
  return active
    ? "h-9 rounded-full bg-default px-3 text-accent [&>svg]:size-4"
    : "h-9 rounded-full bg-default px-3 text-foreground [&>svg]:size-4";
}

/**
 * Filter capsule (docs/architecture/console-ia.md §7「列表交互约定」): a
 * round `Dropdown` single-select menu — funnel icon + name when unfiltered,
 * or "名称：当前值" in accent text when active. Selecting an item applies
 * immediately (the menu closes on select); the first item is "全部…" unless
 * the filter has no "all" option (e.g. granularity).
 */
export function FilterCapsule({
  name,
  ariaLabel,
  value,
  allLabel,
  options,
  onChange,
  active: activeOverride,
}: FilterCapsuleProps) {
  const selected = options.find((option) => option.value === value);
  const active = activeOverride ?? value !== "";
  const text = active ? capsuleLabel(name, selected?.label ?? "") : name;

  const items: readonly FilterCapsuleOption[] =
    allLabel !== undefined ? [{ value: "", label: allLabel }, ...options] : options;

  return (
    <Dropdown>
      <Button
        aria-label={ariaLabel}
        variant="tertiary"
        size="sm"
        className={capsuleTriggerClassName(active)}
      >
        <span aria-hidden="true" className="inline-flex">
          <FilterIcon className="size-4 text-accent" />
        </span>
        <span className="text-sm font-medium">{text}</span>
      </Button>
      <Dropdown.Popover placement="bottom start">
        <Dropdown.Menu
          aria-label={`${name}选项`}
          selectionMode="single"
          selectedKeys={new Set([value])}
          onSelectionChange={(keys) => {
            const next = Array.from(keys)[0];
            if (next === undefined) return;
            onChange(String(next));
          }}
        >
          {items.map((item) => (
            <Dropdown.Item key={item.value || "all"} id={item.value} textValue={item.label}>
              <Dropdown.ItemIndicator />
              <Label>{item.label}</Label>
            </Dropdown.Item>
          ))}
        </Dropdown.Menu>
      </Dropdown.Popover>
    </Dropdown>
  );
}
