// Scenario 2 — sustained load above the project RPM/TPM limit (skeleton).
import { check } from "k6";
import { chatBody, postChat } from "./common.js";

export const options = {
  vus: Number(__ENV.VUS || 30),
  duration: __ENV.DURATION || "30s",
};

export default function () {
  const res = postChat(chatBody());
  check(res, {
    "never 5xx": (r) => r.status < 500,
    "429 carries error code, Retry-After and x-ratelimit-*": (r) =>
      r.status !== 429 ||
      (String(r.body).includes("rate_limit_exceeded") &&
        Boolean(r.headers["Retry-After"]) &&
        Boolean(r.headers["X-Ratelimit-Limit-Requests"] || r.headers["x-ratelimit-limit-requests"])),
  });
}
