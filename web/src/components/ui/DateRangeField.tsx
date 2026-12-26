"use client";

import { Calendar, DateField, DatePicker, DateRangePicker, Label, RangeCalendar, TimeField } from "@heroui/react";
import type { DateValue, TimeValue } from "@heroui/react";
import { isoToPickerRange, pickerValueToIso, isoToPickerValue } from "@/lib/dateRange";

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
}: DateRangeFieldProps) {
  const value = isoToPickerRange(from, to);

  const handleChange = (next: { start: DateValue; end: DateValue } | null) => {
    if (!next) return;
    onChange({ from: pickerValueToIso(next.start), to: pickerValueToIso(next.end) });
  };

  return (
    <div data-slot="date-range-field">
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

export type DateTimeFieldProps = {
  /** Accessible name of the date/time field. */
  label: string;
  /** Accessible name of the calendar popover. */
  calendarLabel?: string;
  /** UTC RFC 3339 timestamp shown in the field ("" when empty). */
  value: string;
  /** Called with the UTC RFC 3339 timestamp ("" when cleared). */
  onChange: (value: string) => void;
  /** Optional validation message shown under the group. */
  error?: string | null;
  isDisabled?: boolean;
};

/**
 * Single date/time field composed from HeroUI `DatePicker` + `DateField` +
 * `Calendar` + `TimeField` (minute granularity, 24-hour clock, hidden time
 * zone) — replaces the native `datetime-local` input in the create-key form.
 * The value is the UTC RFC 3339 string sent to the API.
 */
export function DateTimeField({
  label,
  calendarLabel,
  value,
  onChange,
  error,
  isDisabled,
}: DateTimeFieldProps) {
  return (
    <div data-slot="date-time-field">
      <DatePicker
        value={isoToPickerValue(value)}
        onChange={(next) => onChange(next ? pickerValueToIso(next) : "")}
        granularity="minute"
        hourCycle={24}
        hideTimeZone
        shouldForceLeadingZeros
        isDisabled={isDisabled}
        isInvalid={Boolean(error)}
      >
        {({ state }) => (
          <>
            <Label className="text-sm font-medium text-foreground">{label}</Label>
            <DateField.Group fullWidth>
              <DateField.Input>{(segment) => <DateField.Segment segment={segment} />}</DateField.Input>
              <DateField.Suffix>
                <DatePicker.Trigger aria-label="打开日历">
                  <DatePicker.TriggerIndicator />
                </DatePicker.Trigger>
              </DateField.Suffix>
            </DateField.Group>
            <DatePicker.Popover className="flex w-[300px] max-w-[92vw] flex-col gap-3 p-3">
              <Calendar aria-label={calendarLabel ?? label} className="w-full">
                <Calendar.Header>
                  <Calendar.YearPickerTrigger>
                    <Calendar.YearPickerTriggerHeading />
                    <Calendar.YearPickerTriggerIndicator />
                  </Calendar.YearPickerTrigger>
                  <Calendar.NavButton slot="previous" />
                  <Calendar.NavButton slot="next" />
                </Calendar.Header>
                <Calendar.Grid>
                  <Calendar.GridHeader>
                    {(day) => <Calendar.HeaderCell>{day}</Calendar.HeaderCell>}
                  </Calendar.GridHeader>
                  <Calendar.GridBody>
                    {(date) => <Calendar.Cell date={date} />}
                  </Calendar.GridBody>
                </Calendar.Grid>
                <Calendar.YearPickerGrid>
                  <Calendar.YearPickerGridBody>
                    {({ year }) => <Calendar.YearPickerCell year={year} />}
                  </Calendar.YearPickerGridBody>
                </Calendar.YearPickerGrid>
              </Calendar>
              <div className="flex items-center justify-between gap-3 border-t border-separator pt-3">
                <span className="text-xs font-medium text-muted">时间</span>
                <TimeField
                  aria-label="时间"
                  granularity="minute"
                  hourCycle={24}
                  hideTimeZone
                  shouldForceLeadingZeros
                  value={state.timeValue as TimeValue | null}
                  onChange={(next) =>
                    state.setTimeValue(next as TimeValue)
                  }
                >
                  <TimeField.Group variant="secondary">
                    <TimeField.Input>
                      {(segment) => <TimeField.Segment segment={segment} />}
                    </TimeField.Input>
                  </TimeField.Group>
                </TimeField>
              </div>
            </DatePicker.Popover>
          </>
        )}
      </DatePicker>
      {error ? (
        <p role="alert" data-slot="field-error" className="mt-1 text-xs text-danger">
          {error}
        </p>
      ) : (
        <p className="mt-1 text-xs text-muted">留空表示不过期；过期时间最长 1 年。</p>
      )}
    </div>
  );
}
