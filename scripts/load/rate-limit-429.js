// Scenario 2 — sustained load above the project RPM/TPM limit (skeleton).
import http from "k6/http";
import { check } from "k6";

const BASE_URL = __ENV.BASE_URL || "http://localhost:8080";
const API_KEY = __ENV.API_KEY || "";
const MODEL = __ENV.MODEL || "gpt-4o-mini";

export const options = {
  vus: Number(__ENV.VUS || 30),
  duration: __ENV.DURATION || "30s",
};

export default function () {
  const res = http.post(
    `${BASE_URL}/v1/chat/completions`,
    JSON.stringify({ model: MODEL, messages: [{ role: "user", content: "hello" }] }),
    {
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${API_KEY}` },
    },
  );
  check(res, {
    "never 5xx": (r) => r.status < 500,
    "429 carries error code and Retry-After": (r) =>
      r.status !== 429 ||
      (Boolean(r.headers["Retry-After"]) && String(r.body).includes("rate_limit_exceeded")),
  });
}
