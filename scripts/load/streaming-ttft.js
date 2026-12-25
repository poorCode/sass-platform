// Scenario 3 — streaming TTFT / latency baseline (skeleton).
//
// True time-to-first-token needs a streaming client: k6's http.post buffers
// the whole body before returning. Until a k6/x/http streaming client is wired
// in IMP-19 this script records full-stream duration as `stream_duration_ms`
// (not TTFT) so the metric name does not overstate what was measured.
import { check } from "k6";
import { Trend } from "k6/metrics";
import { chatBody, postChat } from "./common.js";

const streamDuration = new Trend("stream_duration_ms", true);

export const options = {
  vus: Number(__ENV.VUS || 5),
  duration: __ENV.DURATION || "1m",
};

export default function () {
  const started = Date.now();
  const res = postChat(chatBody({ stream: true }), { timeout: "35m" });
  streamDuration.add(Date.now() - started);
  check(res, {
    "status 200": (r) => r.status === 200,
    "ends with [DONE]": (r) => String(r.body).includes("data: [DONE]"),
  });
}
