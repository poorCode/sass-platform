"use client";

import { DateField, DateRangePicker, Label, RangeCalendar } from "@heroui/react";
import type { DateValue } from "@heroui/react";
import { isoToPickerRange } from "@/lib/dateRange";

export type DateRangeFieldProps = {
  /** Accessible name of the start field (default "开始时间"). */
  startLabel?: string;
  /** Accessible name of the end field (default "结束时间"). */
  endLabel?: string;
  /** Accessible name of the range calendar. */
  calendarLabel?: string;
  /** UTC RFC 3339 bounds shown in the fields ("" when empty). */
  from: string;
  to: string;
  /** Called with the UTC RFC 3339 `{from, to}` after each picker change. */
  onChange: (range: { from: string; to: string }) => void;
  /** Optional validation message shown under the group. */
  error?: string | null;
  className?: string;
};

/**
 * Date/time range field composed from HeroUI `DateRangePicker` +
 * `DateField` + `RangeCalendar` (docs/architecture/console-ia.md §7
 * 「列表交互约定」: minute granularity, 24-hour clock, hidden time zone).
 * The calendar opens from the trigger icon; `from`/`to` are UTC strings from
 * the URL and are written back as UTC RFC 3339 on every complete change.
 */
export function DateRangeField({
  startLabel = "开始时间",
  endLabel = "结束时间",
  calendarLabel = "选择时间范围",
  from,
  to,
  onChange,
  error,
  className,
}: DateRangeFieldProps) {
  const value = isoToPickerRange(from, to);

  const handleChange = (next: { start: DateValue; end: DateValue } | null) => {
    if (!next) return;
    // Both ends are ZonedDateTime (granularity="minute") in the browser zone.
    const start = next.start as DateValue & { toDate: () => Date };
    const end = next.end as DateValue & { toDate: () => Date };
    const fromIso = start.toDate().toISOString().replace(/\.\d{3}Z$/, "Z");
    const toIso = end.toDate().toISOString().replace(/\.\d{3}Z$/, "Z");
    onChange({ from: fromIso, to: toIso });
  };

  return (
    <div className={className} data-slot="date-range-field">
      <DateRangePicker
        value={value}
        onChange={handleChange}
        granularity="minute"
        hourCycle={24}
        hideTimeZone
        shouldForceLeadingZeros
        isInvalid={Boolean(error)}
      >
        <Label className="sr-only">{calendarLabel}</Label>
        <DateField.Group fullWidth>
          <DateField.InputContainer>
            <DateField.Input slot="start" aria-label={startLabel}>
              {(segment) => <DateField.Segment segment={segment} />}
            </DateField.Input>
            <DateRangePicker.RangeSeparator />
            <DateField.Input slot="end" aria-label={endLabel}>
              {(segment) => <DateField.Segment segment={segment} />}
            </DateField.Input>
          </DateField.InputContainer>
          <DateField.Suffix>
            <DateRangePicker.Trigger aria-label="打开日历">
              <DateRangePicker.TriggerIndicator />
            </DateRangePicker.Trigger>
          </DateField.Suffix>
        </DateField.Group>
        <DateRangePicker.Popover className="flex w-full max-w-72 flex-col gap-3 p-3">
          <RangeCalendar aria-label={calendarLabel} className="w-full">
            <RangeCalendar.Header>
              <RangeCalendar.YearPickerTrigger>
                <RangeCalendar.YearPickerTriggerHeading />
                <RangeCalendar.YearPickerTriggerIndicator />
              </RangeCalendar.YearPickerTrigger>
              <RangeCalendar.NavButton slot="previous" />
              <RangeCalendar.NavButton slot="next" />
            </RangeCalendar.Header>
            <RangeCalendar.Grid>
              <RangeCalendar.GridHeader>
                {(day) => <RangeCalendar.HeaderCell>{day}</RangeCalendar.HeaderCell>}
              </RangeCalendar.GridHeader>
              <RangeCalendar.GridBody>
                {(date) => <RangeCalendar.Cell date={date} />}
              </RangeCalendar.GridBody>
            </RangeCalendar.Grid>
            <RangeCalendar.YearPickerGrid>
              <RangeCalendar.YearPickerGridBody>
                {({ year }) => <RangeCalendar.YearPickerCell year={year} />}
              </RangeCalendar.YearPickerGridBody>
            </RangeCalendar.YearPickerGrid>
          </RangeCalendar>
        </DateRangePicker.Popover>
      </DateRangePicker>
      {error ? (
        <p role="alert" data-slot="field-error" className="mt-1 text-xs text-danger">
          {error}
        </p>
      ) : null}
    </div>
  );
}
