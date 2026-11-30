import { expect, test, vi } from "vitest";
import { createAdminApi } from "./api";
import type { Agent, DemoRun } from "./api-types";
import { listActiveDemoAgents, newlyActiveDemoAgent, runStatus, scenarios } from "./demo";

const agent: Agent = {
  id: "fresh", name: "demo-0193a0d2-5c1e-7a00-8000-000000000042", status: "active", version: 1,
  wallet_address: "0x", created_at: "2026-11-28T14:00:00Z", updated_at: "2026-11-28T14:00:00Z",
};

test("tracks a single new demo agent and ignores preexisting or non-demo agents", () => {
  const data = [
    agent,
    { ...agent, id: "old", name: "demo-1" },
    { ...agent, id: "other", name: "demo-operator" },
    { ...agent, id: "paused", name: "demo-2", status: "paused" as const },
  ];
  expect(newlyActiveDemoAgent({ data, next_cursor: null }, new Set(["old"]))).toBe(agent);
  expect(newlyActiveDemoAgent({ data, next_cursor: null }, new Set())).toBeUndefined();
  expect(newlyActiveDemoAgent({ data, next_cursor: "another-page" }, new Set(["old"]))).toBeUndefined();
  expect(newlyActiveDemoAgent({ data, next_cursor: null }, new Set(["old", "fresh"]))).toBeUndefined();
});

const result: DemoRun = {
  run_id: "run", scenario: "research-agent", agent_id: agent.id, started_at: "", finished_at: "", passed: true,
  steps: [], checks: [{ name: "spent", expected: "220000", actual: "220000", passed: true, invariant: "INV-3" }],
};

test("only marks a successful run with reported checks as passing", () => {
  expect(runStatus()).toBeUndefined();
  expect(runStatus(result)).toBe("PASS");
  expect(runStatus({ ...result, passed: false })).toBe("FAIL");
  expect(runStatus({ ...result, checks: [] })).toBe("FAIL");
  expect(runStatus({ ...result, checks: [{ ...result.checks[0], actual: "0", passed: false }] })).toBe("FAIL");
});

test("calls only documented admin endpoints for reset, discovery and the scenario order", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>().mockResolvedValueOnce(Response.json({
    agent, budget: { limit: "1000000", spent: "0", reserved: "0", available: "1000000" },
    policy: { per_tx_max: "500000", daily_limit: "5000000" }, previous_agent_id: null,
  })).mockResolvedValueOnce(Response.json({ data: [], next_cursor: null }));

  const api = createAdminApi({ baseUrl: "http://localhost:8080", token: "fixture", fetch });
  await expect(api.resetDemo()).resolves.toMatchObject({ policy: { per_tx_max: "500000" } });
  const signal = new AbortController().signal;
  await listActiveDemoAgents(api, signal);
  for (const { name } of scenarios) {
    fetch.mockResolvedValueOnce(Response.json({ ...result, scenario: name }));
    await api.runDemoScenario(name, signal);
  }

  expect(fetch.mock.calls.map(([url, init]) => [new URL(String(url)).pathname, init?.method])).toEqual([
    ["/v1/admin/demo/reset", "POST"],
    ["/v1/admin/agents", "GET"],
    ["/v1/admin/demo/scenarios/research-agent", "POST"],
    ["/v1/admin/demo/scenarios/duplicate-retry", "POST"],
    ["/v1/admin/demo/scenarios/concurrent-burst", "POST"],
    ["/v1/admin/demo/scenarios/settlement-timeout", "POST"],
  ]);
  expect(new URL(String(fetch.mock.calls[1][0])).searchParams.get("q")).toBe("demo-");
  expect(fetch.mock.calls.every(([, options]) => new Headers(options?.headers).get("Authorization") === "Bearer fixture")).toBe(true);
  expect(fetch.mock.calls.every(([, options]) => options?.body === undefined)).toBe(true);
});
