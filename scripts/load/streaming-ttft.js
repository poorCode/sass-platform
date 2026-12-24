// Scenario 3 — streaming TTFT / latency baseline (skeleton).
import http from "k6/http";
import { check } from "k6";
import { Trend } from "k6/metrics";

const BASE_URL = __ENV.BASE_URL || "http://localhost:8080";
const API_KEY = __ENV.API_KEY || "";
const MODEL = __ENV.MODEL || "gpt-4o-mini";

const ttft = new Trend("ttft_ms", true);

export const options = {
  vus: Number(__ENV.VUS || 5),
  duration: __ENV.DURATION || "1m",
};

export default function () {
  const started = Date.now();
  const res = http.post(
    `${BASE_URL}/v1/chat/completions`,
    JSON.stringify({
      model: MODEL,
      stream: true,
      messages: [{ role: "user", content: "tell me a short story" }],
    }),
    {
      headers: { "Content-Type": "application/json", Authorization: `Bearer ${API_KEY}` },
      // k6 collects the full body before returning; use the response timings
      // to approximate TTFT until a streaming client is wired in IMP-19.
      timeout: "35m",
    },
  );
  ttft.add(Date.now() - started);
  check(res, {
    "status 200": (r) => r.status === 200,
    "ends with [DONE]": (r) => String(r.body).includes("data: [DONE]"),
  });
}
