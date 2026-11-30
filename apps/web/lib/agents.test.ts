import { expect, test, vi } from "vitest";
import { parseFundingAmount } from "./agents";
import { createAdminApi } from "./api";

test.each([
  ["1.25", "1250000"],
  [" .000001 ", "1"],
  ["0001.000001", "1000001"],
  ["1.", "1000000"],
  ["999999999999.999999", "999999999999999999"],
])("parses the USD amount %s into exact atomic units", (input, units) => {
  expect(parseFundingAmount(input)).toBe(units);
});

test.each(["", ".", "0", "0.000000", "-1", "+1", "1e3", "0.0000001", "1,000", "1000000000000"])(
  "rejects an invalid funding amount %j",
  (input) => expect(parseFundingAmount(input)).toBeUndefined(),
);

test("reads the M3 policy field names and preserves null for an unset limit", async () => {
  const rules = { per_purchase_max: "200000", daily_limit: null };
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValue(Response.json(rules, {
    headers: { ETag: '"4"' },
  }));
  const api = createAdminApi({ baseUrl: "http://localhost:8080", token: "fixture", fetch });
  const policy = await api.getPolicy("agent");
  expect(policy.per_purchase_max).toBe("200000");
  expect(policy.daily_limit).toBeNull();
  expect(String(fetch.mock.calls[0][0])).toBe("http://localhost:8080/v1/admin/agents/agent/policy");
});

test("returns authoritative budget figures from the M3 funding response", async () => {
  const budget = { limit: "1500000", reserved: "50000", spent: "250000", available: "1200000" };
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValue(Response.json({ agent_id: "agent", ...budget }));
  const api = createAdminApi({ baseUrl: "http://localhost:8080", token: "fixture", fetch });
  await expect(api.fundAgent("agent", "500000", "fixture-operation")).resolves.toMatchObject(budget);
});
