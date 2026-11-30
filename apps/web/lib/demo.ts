import type { AdminApi } from "./api";
import type { Agent, DemoRun, DemoScenario, Page } from "./api-types";

export const demoEnabled = process.env.NEXT_PUBLIC_AGENTPAY_DEMO_MODE === "true";

export const scenarios = [
  { name: "research-agent", description: "Buy market data, news and sentiment. Policy must deny the premium report." },
  { name: "duplicate-retry", description: "Repeat the same purchase with one idempotency key and verify a single charge." },
  { name: "concurrent-burst", description: "Run 50 parallel purchases against a $0.20 sandbox budget." },
  { name: "settlement-timeout", description: "Watch a lost settlement response stay reserved until reconciliation." },
] as const satisfies readonly { name: DemoScenario; description: string }[];

export function runStatus(run?: DemoRun) {
  if (!run) return undefined;
  return run.passed && run.checks.length > 0 && run.checks.every(({ passed }) => passed) ? "PASS" : "FAIL";
}

// Docs show demo-N. The runner also uses its UUIDv7 run ID in the name.
const demoAgentName = /^demo-(?:\d+|[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})$/i;

export function listActiveDemoAgents(api: AdminApi, signal: AbortSignal) {
  return api.listAgents({ status: "active", q: "demo-", limit: 50 }, signal);
}

export function newlyActiveDemoAgent(page: Page<Agent>, before: ReadonlySet<string>) {
  if (page.next_cursor) return undefined;
  const candidates = page.data.filter(({ id, name, status }) =>
    !before.has(id) && status === "active" && demoAgentName.test(name));
  return candidates.length === 1 ? candidates[0] : undefined;
}
