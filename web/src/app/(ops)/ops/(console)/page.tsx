import { redirect } from "next/navigation";

// The `/ops` redirect runs behind the `(console)` session guard, so this
// segment blocks. A layout's `instant = false` does not cover child pages;
// opt this segment out of instant-navigation validation itself.
export const instant = false;

/**
 * `/ops` is the ops console home; it redirects to the model catalog list
 * (docs/architecture/ops-console.md §5).
 */
export default function OpsHomePage() {
  redirect("/ops/models");
}
