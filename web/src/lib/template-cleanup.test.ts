import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

/**
 * T-WEB-07: after copying heroui-template's feat/template-core and removing the
 * Sample Page composition and /example route, no source or e2e file may still
 * reference the removed template assets.
 */

const ROOT = join(__dirname, "..", "..");
const SCAN_DIRS = ["src", "e2e"];

const FORBIDDEN: readonly { pattern: RegExp; why: string }[] = [
  { pattern: /components\/dashboard/, why: "Sample Page components directory" },
  { pattern: /lib\/dashboard/, why: "Sample Page sample data modules" },
  { pattern: /lib\/employees/, why: "Sample Page employees data module" },
  { pattern: /["'`(]\/example\b/, why: "/example route" },
  { pattern: /Admin Template/, why: "template branding" },
  { pattern: /Sample Page/, why: "Sample Page wording" },
];

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      out.push(...walk(full));
    } else if (/\.(tsx?|css)$/.test(entry)) {
      out.push(full);
    }
  }
  return out;
}

describe("template cleanup (T-WEB-07)", () => {
  const files = SCAN_DIRS.flatMap((dir) => walk(join(ROOT, dir))).filter(
    (file) => !file.endsWith("template-cleanup.test.ts"),
  );

  it("has files to scan", () => {
    expect(files.length).toBeGreaterThan(10);
  });

  it("leaves no references to the removed Sample Page or /example route", () => {
    const hits: string[] = [];
    for (const file of files) {
      const text = readFileSync(file, "utf8");
      for (const { pattern, why } of FORBIDDEN) {
        if (pattern.test(text)) {
          hits.push(`${relative(ROOT, file)}: ${why} (${pattern})`);
        }
      }
    }
    expect(hits).toEqual([]);
  });

  it("does not ship the removed directories", () => {
    const removed = [
      "src/components/dashboard",
      "src/lib/dashboard.ts",
      "src/lib/dashboard-charts.ts",
      "src/lib/employees.ts",
      "src/app/(app)/example",
      "e2e/dashboard-controls.spec.ts",
    ];
    for (const rel of removed) {
      expect(() => statSync(join(ROOT, rel))).toThrow();
    }
  });
});
