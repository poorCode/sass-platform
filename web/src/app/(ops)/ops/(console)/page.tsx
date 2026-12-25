import { redirect } from "next/navigation";

/**
 * `/ops` is the ops console home; it redirects to the model catalog list
 * (docs/architecture/ops-console.md §5).
 */
export default function OpsHomePage() {
  redirect("/ops/models");
}
