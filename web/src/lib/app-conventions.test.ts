import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

/**
 * Deterministic guards for the Next.js App Router conventions in this repo:
 *
 * - `cacheComponents` validates every page segment in dev; a layout's
 *   `instant = false` does not cover child pages, so every `page.tsx` that
 *   reads the session cookie / searchParams must export `instant = false`
 *   itself (see web/README.md "Architecture").
 * - Date/time inputs use the HeroUI picker primitives (`DateTimeField` /
 *   `DateRangeField`), never native `<input type="date|time|datetime-local">`
 *   (CODING_STANDARDS.md "UI").
 */

const ROOT = join(__dirname, "..", "..");
const APP_DIR = join(ROOT, "src", "app");

function walk(dir: string, match: RegExp): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      out.push(...walk(full, match));
    } else if (match.test(entry)) {
      out.push(full);
    }
  }
  return out;
}

describe("app router conventions", () => {
  it("every page.tsx opts out of instant-navigation validation", () => {
    const pages = walk(APP_DIR, /^page\.tsx$/);
    expect(pages.length).toBeGreaterThan(10);
    const missing = pages
      .filter((file) => !/^export const instant = false;$/m.test(readFileSync(file, "utf8")))
      .map((file) => relative(ROOT, file));
    expect(missing).toEqual([]);
  });

  it("has no native date/time inputs (use HeroUI DatePicker / DateRangePicker)", () => {
    const files = walk(join(ROOT, "src"), /\.tsx$/);
    expect(files.length).toBeGreaterThan(10);
    // type="date" | type='time' | type="datetime-local" | type={"month"} ...
    const nativeDateTime = /\btype\s*=\s*(?:"(?:date|time|datetime-local|month|week)"|'(?:date|time|datetime-local|month|week)'|\{\s*["'`](?:date|time|datetime-local|month|week)["'`]\s*\})/;
    const hits: string[] = [];
    for (const file of files) {
      const text = readFileSync(file, "utf8");
      const match = text.match(nativeDateTime);
      if (match) hits.push(`${relative(ROOT, file)}: ${match[0]}`);
    }
    expect(hits).toEqual([]);
  });
});
