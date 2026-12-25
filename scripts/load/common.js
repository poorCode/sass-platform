// Shared configuration helpers for the k6 load scripts (manual runs only).
import http from "k6/http";

export const BASE_URL = __ENV.BASE_URL || "http://localhost:8080";
export const API_KEY = __ENV.API_KEY || "";
export const MODEL = __ENV.MODEL || "gpt-4o-mini";

export function headers(extra = {}) {
  return {
    "Content-Type": "application/json",
    Authorization: `Bearer ${API_KEY}`,
    ...extra,
  };
}

export function chatBody(extra = {}) {
  return JSON.stringify({
    model: MODEL,
    messages: [{ role: "user", content: "hello" }],
    max_completion_tokens: 16,
    ...extra,
  });
}

export function postChat(body, params = {}) {
  return http.post(`${BASE_URL}/v1/chat/completions`, body, {
    headers: headers(),
    ...params,
  });
}
