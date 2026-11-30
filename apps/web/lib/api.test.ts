import { expect, test, vi } from "vitest";
import { ApiError, createAdminApi } from "./api";

const baseUrl = "http://localhost:8080";
const token = "synthetic-test-token";

function setup(response: Response) {
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValue(response);
  return { api: createAdminApi({ baseUrl, token, fetch }), fetch };
}

test("uses the admin route and sends only explicitly supplied bearer auth", async () => {
  const points = [{ date: "2026-11-28", volume: "999999999999999999", tx_count: 3 }];
  const { api, fetch } = setup(Response.json(points));
  const signal = new AbortController().signal;

  await expect(api.getVolume(undefined, signal)).resolves.toEqual(points);
  const [url, request] = fetch.mock.calls[0];
  expect(String(url)).toBe(baseUrl + "/v1/admin/stats/volume?days=7");
  expect(request).toMatchObject({
    method: "GET", credentials: "omit", cache: "no-store", redirect: "error", signal,
  });
  expect(new Headers(request?.headers).get("Authorization")).toBe(`Bearer ${token}`);
});

test("encodes payment filters, and leaves omitted keys out", async () => {
  const page = { data: [], next_cursor: null };
  const { api, fetch } = setup(Response.json(page));
  const cursor = "opaque&state=FAILED";
  const from = "2026-11-28T14:01:20+01:00";

  await expect(api.listPayments({ state: "UNKNOWN", cursor, from, limit: 10 })).resolves.toEqual(page);
  const url = new URL(String(fetch.mock.calls[0][0]));
  expect(url.pathname).toBe("/v1/admin/payments");
  expect(Object.fromEntries(url.searchParams)).toEqual({ state: "UNKNOWN", cursor, from, limit: "10" });
});

test("sends the caller's idempotency key and exact atomic strings on funding", async () => {
  const { api, fetch } = setup(new Response(null, { status: 204 }));
  await api.fundAgent("id/with?reserved", "999999999999999999", "fund-intent-abcd");
  const [url, request] = fetch.mock.calls[0];
  expect(String(url)).toBe(baseUrl + "/v1/admin/agents/id%2Fwith%3Freserved/fund");
  expect(request?.method).toBe("POST");
  expect(request?.body).toBe('{"amount":"999999999999999999"}');
  const headers = new Headers(request?.headers);
  expect(headers.get("Content-Type")).toBe("application/json");
  expect(headers.get("Idempotency-Key")).toBe("fund-intent-abcd");

  await expect(api.fundAgent("id", "1", "")).rejects.toThrow("idempotency key");
  expect(fetch).toHaveBeenCalledTimes(1);
});

test("forwards the optional version on pause/resume", async () => {
  const { api, fetch } = setup(Response.json({ status: "paused" }));
  await api.setAgentStatus("agent-id", "paused", 5);
  const [url, request] = fetch.mock.calls[0];
  expect(String(url)).toBe(baseUrl + "/v1/admin/agents/agent-id");
  expect(request).toMatchObject({ method: "PATCH", body: '{"status":"paused"}' });
  expect(new Headers(request?.headers).get("If-Match")).toBe("5");
});

test("decodes problem+json including AgentPay extensions", async () => {
  const problem = {
    status: 400,
    type: "https://agentpay.dev/problems/invalid_request",
    title: "Invalid request",
    code: "invalid_request",
    detail: "Check the supplied field",
    instance: "/v1/admin/agents",
    errors: [{ field: "name", message: "Already taken" }],
    request_id: "trace-body",
    payment_id: "payment-id",
    reason: "field_validation",
  };
  const { api } = setup(new Response(JSON.stringify(problem), {
    status: 400,
    headers: { "Content-Type": "application/problem+json; charset=utf-8", "X-Request-Id": "trace-header" },
  }));

  const request = api.createAgent("example");
  await expect(request).rejects.toBeInstanceOf(ApiError);
  await expect(request).rejects.toMatchObject({
    status: problem.status,
    code: problem.code,
    message: problem.detail,
    requestId: problem.request_id,
    problem,
  });
});

test("keeps HTTP status, retry hint and request ID when the problem body is unusable", async () => {
  const { api } = setup(new Response("<h1>Not available</h1>", {
    status: 503,
    headers: { "Content-Type": "application/problem+json", "X-Request-Id": "trace-header", "Retry-After": "2" },
  }));

  await expect(api.getOverview()).rejects.toMatchObject({
    status: 503, code: "http_error", requestId: "trace-header", retryAfter: "2",
    message: "AgentPay API returned HTTP 503.",
  });
});

test.each(["text/html", "application/json"])("rejects invalid success bodies with %s", async (contentType) => {
  const { api } = setup(new Response("<h1>Unexpected</h1>", {
    headers: { "Content-Type": contentType },
  }));
  await expect(api.getOverview()).rejects.toMatchObject({ status: 200, code: "invalid_response" });
});

test("reports network errors and preserves intentional cancellation", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>();
  const api = createAdminApi({ baseUrl, token, fetch });
  fetch.mockRejectedValueOnce(new TypeError("Failed to fetch"));
  await expect(api.getOverview()).rejects.toMatchObject({ code: "network_error", status: null });

  const cause = new DOMException("Cancelled", "AbortError");
  const signal = AbortSignal.abort(cause);
  fetch.mockRejectedValueOnce(cause);
  await expect(api.getOverview(7, signal)).rejects.toBe(cause);
});

test("rejects missing credentials, credential-bearing URLs, and dot segments", () => {
  expect(() => createAdminApi({ baseUrl, token: "" })).toThrow("bearer token");
  expect(() => createAdminApi({ baseUrl: "http://example:pass@localhost:8080", token })).toThrow("without credentials");
  const { api, fetch } = setup(Response.json({}));
  expect(() => api.getAgent("..")).toThrow("path segment");
  expect(fetch).not.toHaveBeenCalled();
});
