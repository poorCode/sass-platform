import type { Locator } from "@playwright/test";

// E2E runs on macOS locally and Linux (ubuntu-latest) in CI. Computed-style
// assertions must be platform-neutral: normalise OS-dependent values (e.g. the
// font stack's `BlinkMacSystemFont` vs `system-ui` slot) instead of asserting
// one platform's exact output. See CODING_STANDARDS.md.

/** Desktop layout is ≥768px (Tailwind `md`), matching the app breakpoint. */
export const isDesktop = ({ viewport }: { viewport: { width: number } | null }) =>
  (viewport?.width ?? 1440) >= 768;

/**
 * Composite an element's (possibly oklab/alpha) background over a base colour
 * and return the painted sRGB channels plus the raw computed background.
 */
export async function tint(
  locator: Locator,
  base: [number, number, number] = [255, 255, 255],
) {
  return locator.evaluate((el, base) => {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    const ctx = canvas.getContext("2d")!;
    ctx.fillStyle = `rgb(${base[0]}, ${base[1]}, ${base[2]})`;
    ctx.fillRect(0, 0, 1, 1);
    ctx.fillStyle = getComputedStyle(el).backgroundColor;
    ctx.fillRect(0, 0, 1, 1);
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
    const raw = getComputedStyle(el).backgroundColor;
    return { r, g, b, a, raw };
  }, base);
}