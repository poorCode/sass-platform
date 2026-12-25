import { describe, expect, it } from "vitest";
import {
  ApiError,
  buildRequestHeaders,
  consoleApiUrl,
  isWriteMethod,
  parseJsonResponse,
  requestJson,
} from "./api";

describe("consoleApiUrl", () => {
  it("joins the configured CONSOLE_API_URL with the /console/api prefix", () => {
    expect(consoleApiUrl("/session", "http://127.0.0.1:8081")).toBe(
      "http://127.0.0.1:8081/console/api/session",
    );
    expect(consoleApiUrl("projects?limit=5", "http://console-api:8081/")).toBe(
      "http://console-api:8081/console/api/projects?limit=5",
    );
  });

  it("returns the same-origin relative path when no base URL is given (browser BFF)", () => {
    expect(consoleApiUrl("/session")).toBe("/console/api/session");
    expect(consoleApiUrl("projects?limit=5")).toBe("/console/api/projects?limit=5");
  });

  it("does not double-prefix a path that already starts with /console/api", () => {
    expect(consoleApiUrl("/console/api/session", "http://api:8081")).toBe(
      "http://api:8081/console/api/session",
    );
  });
});

describe("isWriteMethod", () => {
  it("treats POST/PATCH/PUT/DELETE as writes and GET/HEAD as reads", () => {
    expect(isWriteMethod("POST")).toBe(true);
    expect(isWriteMethod("PATCH")).toBe(true);
    expect(isWriteMethod("PUT")).toBe(true);
    expect(isWriteMethod("DELETE")).toBe(true);
    expect(isWriteMethod("POST".toLowerCase())).toBe(true);
    expect(isWriteMethod("GET")).toBe(false);
    expect(isWriteMethod("HEAD")).toBe(false);
    expect(isWriteMethod(undefined)).toBe(false);
  });
});

describe("buildRequestHeaders", () => {
  it("adds JSON content-type and request id for JSON bodies", () => {
    const headers = buildRequestHeaders({
      method: "POST",
      body: { a: 1 },
      csrfToken: "csrf-1",
      requestId: "req_1",
    });
    expect(headers.get("content-type")).toBe("application/json");
    expect(headers.get("accept")).toBe("application/json");
    expect(headers.get("x-request-id")).toBe("req_1");
    expect(headers.get("x-csrf-token")).toBe("csrf-1");
  });

  it("forwards the Cookie header when supplied (server-side fetch)", () => {
    const headers = buildRequestHeaders({
      method: "GET",
      cookie: "__Host-session=abc",
      requestId: "req_2",
    });
    expect(headers.get("cookie")).toBe("__Host-session=abc");
    expect(headers.get("x-csrf-token")).toBeNull();
  });

  it("only sends X-CSRF-Token on write requests", () => {
    expect(buildRequestHeaders({ method: "GET", csrfToken: "csrf-1" }).get("x-csrf-token")).toBeNull();
    expect(buildRequestHeaders({ method: "DELETE", csrfToken: "csrf-1" }).get("x-csrf-token")).toBe(
      "csrf-1",
    );
  });
});

describe("parseJsonResponse", () => {
  it("returns the parsed JSON body for a 2xx response", async () => {
    const res = new Response(JSON.stringify({ status: "ok" }), {
      status: 200,
      headers: { "content-type": "application/json" },
    });
    await expect(parseJsonResponse(res)).resolves.toEqual({ status: "ok" });
  });

  it("returns undefined for an empty 204/200 body", async () => {
    const res = new Response(null, { status: 204 });
    await expect(parseJsonResponse(res)).resolves.toBeUndefined();
  });

  it("throws an ApiError carrying the envelope and status for non-2xx responses", async () => {
    const res = new Response(
      JSON.stringify({
        error: {
          message: "Invalid email or password.",
          type: "authentication_error",
          param: null,
          code: "invalid_credentials",
          request_id: "req_abc",
        },
      }),
      { status: 401 },
    );
    await expect(parseJsonResponse(res)).rejects.toMatchObject({
      name: "ApiError",
      status: 401,
      code: "invalid_credentials",
      requestId: "req_abc",
    });
  });

  it("carries the Retry-After header on 429 responses", async () => {
    const res = new Response(
      JSON.stringify({
        error: {
          message: "Too many failed attempts. Try again later.",
          type: "rate_limit_error",
          param: null,
          code: "too_many_attempts",
          request_id: "req_429",
        },
      }),
      { status: 429, headers: { "retry-after": "15" } },
    );
    const err = (await parseJsonResponse(res).catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(429);
    expect(err.retryAfter).toBe(15);
  });

  it("synthesises an envelope from the x-request-id header when the body is not an envelope", async () => {
    const res = new Response("bad gateway", { status: 502, headers: { "x-request-id": "req_gw" } });
    const err = await parseJsonResponse(res).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    const apiErr = err as ApiError;
    expect(apiErr.status).toBe(502);
    expect(apiErr.code).toBe("internal_error");
    expect(apiErr.requestId).toBe("req_gw");
  });
});

describe("requestJson", () => {
  it("calls the URL with the built headers and returns the decoded body", async () => {
    let seenUrl = "";
    let seenInit: RequestInit | undefined;
    const fakeFetch: typeof fetch = async (input, init) => {
      seenUrl = String(input);
      seenInit = init;
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    };
    const body = await requestJson<{ ok: boolean }>("/session", {
      baseUrl: "http://127.0.0.1:9000",
      fetchImpl: fakeFetch,
      cookie: "__Host-session=tok",
      requestId: "req_9",
      method: "GET",
    });
    expect(body).toEqual({ ok: true });
    expect(seenUrl).toBe("http://127.0.0.1:9000/console/api/session");
    expect(consoleApiUrl("/session", "http://127.0.0.1:9000")).toBe(
      "http://127.0.0.1:9000/console/api/session",
    );
    const headers = seenInit?.headers as Headers;
    expect(headers.get("cookie")).toBe("__Host-session=tok");
    expect(headers.get("x-request-id")).toBe("req_9");
    expect(seenInit?.credentials).toBe("same-origin");
    expect(seenInit?.cache).toBe("no-store");
  });

  it("serialises the body and sends the CSRF header for writes", async () => {
    let seenInit: RequestInit | undefined;
    const fakeFetch: typeof fetch = async (_input, init) => {
      seenInit = init;
      return new Response(JSON.stringify({ status: "ok" }), { status: 200 });
    };
    await requestJson("/auth/login", {
      baseUrl: "http://127.0.0.1:9000",
      fetchImpl: fakeFetch,
      method: "POST",
      body: { email: "a@b.c", password: "x" },
      csrfToken: "csrf-x",
    });
    expect(seenInit?.method).toBe("POST");
    expect(seenInit?.body).toBe(JSON.stringify({ email: "a@b.c", password: "x" }));
    const headers = seenInit?.headers as Headers;
    expect(headers.get("content-type")).toBe("application/json");
    expect(headers.get("x-csrf-token")).toBe("csrf-x");
  });

  it("throws an ApiError for non-2xx responses", async () => {
    const fakeFetch: typeof fetch = async () =>
      new Response(
        JSON.stringify({
          error: {
            message: "Not authenticated or the session has expired.",
            type: "authentication_error",
            param: null,
            code: "unauthenticated",
            request_id: "req_1",
          },
        }),
        { status: 401 },
      );
    await expect(
      requestJson("/session", { fetchImpl: fakeFetch, requestId: "req_1" }),
    ).rejects.toMatchObject({ status: 401, code: "unauthenticated", requestId: "req_1" });
  });
});
