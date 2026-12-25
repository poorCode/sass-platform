import { describe, expect, it, vi } from "vitest";
import { ApiError, opsApiUrl, opsRequestJson } from "./opsApi";

describe("opsApiUrl", () => {
  it("prefixes /ops/api for both relative and absolute bases", () => {
    expect(opsApiUrl("/models?status=active")).toBe("/ops/api/models?status=active");
    expect(opsApiUrl("models", "http://127.0.0.1:8082/")).toBe(
      "http://127.0.0.1:8082/ops/api/models",
    );
    expect(opsApiUrl("/ops/api/session", "http://ops:8082")).toBe(
      "http://ops:8082/ops/api/session",
    );
  });
});

describe("opsRequestJson", () => {
  it("sends the CSRF header on writes and parses the JSON body", async () => {
    const fetchImpl = vi.fn(async (_url: string | URL | Request, init?: RequestInit) => {
      const headers = init?.headers as Headers;
      expect(headers.get("x-csrf-token")).toBe("csrf-1");
      expect(headers.get("origin")).toBe("http://127.0.0.1:3400");
      expect(init?.body).toBe(JSON.stringify({ status: "disabled", version: 2 }));
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    });
    const result = await opsRequestJson<{ ok: boolean }>("/models/m1/status", {
      method: "POST",
      body: { status: "disabled", version: 2 },
      csrfToken: "csrf-1",
      origin: "http://127.0.0.1:3400",
      fetchImpl: fetchImpl as unknown as typeof fetch,
    });
    expect(result).toEqual({ ok: true });
    expect(fetchImpl).toHaveBeenCalledWith(
      "/ops/api/models/m1/status",
      expect.objectContaining({ method: "POST" }),
    );
  });

  it("throws ApiError with the envelope and request id on failure", async () => {
    const fetchImpl = vi.fn(async () =>
      new Response(
        JSON.stringify({
          error: {
            message: "CSRF check failed.",
            type: "invalid_request_error",
            param: null,
            code: "csrf_failed",
            request_id: "req_x",
          },
        }),
        { status: 403 },
      ),
    );
    await expect(
      opsRequestJson("/orgs/o1/suspend", {
        method: "POST",
        fetchImpl: fetchImpl as unknown as typeof fetch,
      }),
    ).rejects.toBeInstanceOf(ApiError);
  });
});
