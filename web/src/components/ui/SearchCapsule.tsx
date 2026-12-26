"use client";

import { useEffect, useRef, useState } from "react";
import { Label, SearchField } from "@heroui/react";
import { SearchIcon } from "@/components/icons";
import { createDebouncer } from "@/lib/debounce";

export type SearchCapsuleProps = {
  /** Visually-hidden label + accessible name, e.g. "搜索 model_name". */
  label: string;
  /** Placeholder copy. */
  placeholder?: string;
  /** Current committed value (from the URL). */
  value: string;
  /**
   * - "debounce": text search — commits 300ms after typing stops, immediately
   *   on Enter and on clear; suppressed while an IME composition is active.
   * - "enter": exact lookup (email, request_id) — commits on Enter (even when
   *   unchanged, so empty-submit validation can run) and on clear.
   */
  mode?: "debounce" | "enter";
  /** Commit handler (trimmed); Enter in both modes, debounce in debounce mode. */
  onCommit: (value: string) => void;
  /**
   * Clear-button (×) handler. When omitted the capsule commits "" through
   * `onCommit`, ready to clear the URL filter; exact lookups pass their own
   * handler when clearing should return to the empty state instead of
   * validating an empty submit.
   */
  onClear?: () => void;
  /** Optional validation message shown below the field. */
  error?: string | null;
  /** Accessible name of the clear button (default "清除搜索"). */
  clearLabel?: string;
  className?: string;
  inputClassName?: string;
  /** Set false to keep leading/trailing whitespace (default trims). */
  trim?: boolean;
};

/**
 * Search capsule (docs/architecture/console-ia.md §7「列表交互约定」): HeroUI
 * `SearchField` with a search icon, clear button and a visually-hidden label.
 * Debounced mode writes the URL 300ms after typing stops, immediately on
 * Enter/clear, and never during IME composition; enter mode waits for Enter.
 */
export function SearchCapsule({
  label,
  placeholder,
  value,
  mode = "debounce",
  onCommit,
  onClear,
  error,
  clearLabel = "清除搜索",
  className,
  inputClassName,
  trim = true,
}: SearchCapsuleProps) {
  const [text, setText] = useState(value);
  const [committed, setCommitted] = useState(value);
  const [lastProp, setLastProp] = useState(value);
  const debouncer = useRef<ReturnType<typeof createDebouncer<string>> | null>(null);
  const composing = useRef(false);

  if (debouncer.current === null) {
    debouncer.current = createDebouncer<string>(300);
  }

  // Adjust the draft when the URL value changes (render-time state sync, per
  // React "adjusting state when a prop changes"). A value equal to what this
  // capsule just committed keeps the user's in-progress typing; any other
  // change (clear filters, back/forward, URL edit) resets the draft.
  if (value !== lastProp) {
    setLastProp(value);
    if (value !== committed) {
      setCommitted(value);
      setText(value);
    }
  }

  useEffect(() => {
    const current = debouncer.current;
    return () => {
      // Drop any pending debounce on unmount; never commit stale input.
      current?.cancel();
    };
  }, []);

  const normalize = (raw: string) => (trim ? raw.trim() : raw);

  const commit = (raw: string) => {
    debouncer.current?.cancel();
    const next = normalize(raw);
    if (next === committed) return;
    setCommitted(next);
    onCommit(next);
  };

  const submit = () => {
    debouncer.current?.cancel();
    const next = normalize(text);
    if (mode === "enter") {
      // Exact lookups validate on every Enter, even with an unchanged value.
      setCommitted(next);
      onCommit(next);
      return;
    }
    commit(text);
  };

  const schedule = (next: string) => {
    setText(next);
    if (mode !== "debounce" || composing.current) return;
    debouncer.current?.schedule(next, (pending) => commit(pending));
  };

  const clear = () => {
    debouncer.current?.cancel();
    setCommitted("");
    if (onClear) {
      onClear();
      return;
    }
    commit("");
  };

  return (
    <SearchField
      value={text}
      onChange={schedule}
      onSubmit={submit}
      onClear={clear}
      isInvalid={Boolean(error)}
      className={className}
    >
      <Label className="sr-only">{label}</Label>
      <SearchField.Group>
        <SearchField.SearchIcon>
          <SearchIcon className="size-4" />
        </SearchField.SearchIcon>
        <SearchField.Input
          placeholder={placeholder}
          className={inputClassName ?? "w-[220px] max-w-full"}
          onCompositionStart={() => {
            composing.current = true;
          }}
          onCompositionEnd={(event) => {
            composing.current = false;
            schedule(event.currentTarget.value);
          }}
        />
        <SearchField.ClearButton aria-label={clearLabel} />
      </SearchField.Group>
      {error ? (
        <p role="alert" data-slot="field-error" className="text-xs text-danger">
          {error}
        </p>
      ) : null}
    </SearchField>
  );
}
