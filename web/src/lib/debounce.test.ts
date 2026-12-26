import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createDebouncer } from "./debounce";

describe("createDebouncer", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("commits only the latest value after the delay", () => {
    const debouncer = createDebouncer<string>(300);
    const commits: string[] = [];
    debouncer.schedule("a", (v) => commits.push(v));
    vi.advanceTimersByTime(200);
    debouncer.schedule("ab", (v) => commits.push(v));
    vi.advanceTimersByTime(299);
    expect(commits).toEqual([]);
    vi.advanceTimersByTime(1);
    expect(commits).toEqual(["ab"]);
  });

  it("flush commits the pending value immediately and cancel drops it", () => {
    const debouncer = createDebouncer<string>(300);
    const commits: string[] = [];
    debouncer.schedule("x", (v) => commits.push(v));
    debouncer.flush();
    expect(commits).toEqual(["x"]);
    vi.advanceTimersByTime(400);
    expect(commits).toEqual(["x"]);

    debouncer.schedule("y", (v) => commits.push(v));
    debouncer.cancel();
    vi.advanceTimersByTime(400);
    expect(commits).toEqual(["x"]);
    // flush with nothing pending is a no-op.
    debouncer.flush();
    expect(commits).toEqual(["x"]);
  });
});
