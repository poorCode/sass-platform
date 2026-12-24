// Scenario 1 — gateway concurrency (skeleton; run manually, not in PR CI).
import http from "k6/http";
import { check, sleep } from "k6";

const BASE_URL = __ENV.BASE_URL || "http://localhost:8080";
const API_KEY = __ENV.API_KEY || "";
const MODEL = __ENV.MODEL || "gpt-4o-mini";

export const options = {
  scenarios: {
    steady: {
      executor: "ramping-vus",
      startVUs: 1,
      stages: [
        { duration: "30s", target: 20 },
        { duration: "1m", target: 20 },
        { duration: "15s", target: 0 },
      ],
    },
  },
};

export default function () {
  const res = http.post(
    `${BASE_URL}/v1/chat/completions`,
    JSON.stringify({
      model: MODEL,
      messages: [{ role: "user", content: "hello" }],
      max_completion_tokens: 16,
    }),
    {
      headers: {
        "Content-Type": "application/json",
        Authorization: `Bearer ${API_KEY}`,
      },
    },
  );
  check(res, {
    "status 200 or 429": (r) => r.status === 200 || r.status === 429,
    "has x-request-id": (r) => Boolean(r.headers["X-Request-Id"] || r.headers["x-request-id"]),
  });
  sleep(0.1);
}
