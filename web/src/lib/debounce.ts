/**
 * Pure debounce helper used by the search capsule (docs/architecture/
 * console-ia.md §7「列表交互约定」: search commits 300ms after typing stops,
 * Enter/clear commit immediately, IME composition suppresses commits).
 */

export type Debouncer<T> = {
  /** Schedules `commit(value)` after the delay, replacing any pending call. */
  schedule: (value: T, commit: (value: T) => void) => void;
  /** Drops a pending call without committing. */
  cancel: () => void;
  /** Runs a pending call immediately (no-op when nothing is pending). */
  flush: () => void;
};

export function createDebouncer<T>(delayMs = 300): Debouncer<T> {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let pending: { value: T; commit: (value: T) => void } | null = null;

  const cancel = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    pending = null;
  };

  return {
    schedule(value, commit) {
      if (timer !== null) clearTimeout(timer);
      pending = { value, commit };
      timer = setTimeout(() => {
        timer = null;
        const next = pending;
        pending = null;
        if (next) next.commit(next.value);
      }, delayMs);
    },
    cancel,
    flush() {
      if (timer === null) return;
      clearTimeout(timer);
      timer = null;
      const next = pending;
      pending = null;
      if (next) next.commit(next.value);
    },
  };
}
