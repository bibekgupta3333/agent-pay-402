"use client";

import { useCallback, type ReactNode } from "react";
import Link from "next/link";
import { BudgetSummary } from "../../components/BudgetSummary";
import { Money } from "../../components/Money";
import { PaymentTable } from "../../components/PaymentTable";
import { ResourceError } from "../../components/ResourceError";
import type { AdminApi, AgentPolicy } from "../../lib/api";
import type { DemoReset, DemoScenario } from "../../lib/api-types";
import { listActiveDemoAgents, newlyActiveDemoAgent } from "../../lib/demo";
import { useAdminResource } from "../../lib/useAdminResource";
import styles from "../../components/dashboard.module.css";
import demoStyles from "./demo.module.css";

const pollMs = 1_000;
const noAgentNames = new Map<string, string>();

export type DemoAgent = { id: string; name?: string; scenario?: DemoScenario; reset?: DemoReset };
type AgentPanelProps = { api: AdminApi; serviceNames: ReadonlyMap<string, string>; children: ReactNode };

export function LiveDemoAgent({
  before, scenario, api, ...props
}: AgentPanelProps & { before: ReadonlySet<string>; scenario: DemoScenario }) {
  const observe = useCallback(async (signal: AbortSignal) =>
    newlyActiveDemoAgent(await listActiveDemoAgents(api, signal), before) ?? null, [api, before]);
  const candidate = useAdminResource(observe, pollMs);
  const agent = candidate.data;

  return <DemoAgentPanel api={api} agent={agent ? { id: agent.id, name: agent.name, scenario } : undefined} waiting live {...props} />;
}

export function DemoAgentPanel({
  agent, live, waiting, children, ...props
}: AgentPanelProps & { agent?: DemoAgent; live?: boolean; waiting?: boolean }) {
  if (agent) return <AgentTelemetry key={agent.id} agent={agent} live={live} {...props}>{children}</AgentTelemetry>;

  return (
    <>
      <section className={styles.panel}>
        <h2>Demo agent budget</h2>
        <p role="status">{waiting ? "Waiting for the new demo agent…" : "Reset the demo or run a scenario to see its budget."}</p>
      </section>
      {children}
      <section className={styles.panel}>
        <h2>Live payment feed</h2>
        <p>{waiting ? "Payments will appear when the runner identifies the agent." : "No demo payments to show."}</p>
      </section>
    </>
  );
}

function AgentTelemetry({
  agent, api, live, serviceNames, children,
}: AgentPanelProps & { agent: DemoAgent; live?: boolean }) {
  const loadAgent = useCallback((signal: AbortSignal) => api.getAgent(agent.id, signal), [api, agent.id]);
  const loadPayments = useCallback((signal: AbortSignal) =>
    api.listPayments({ agent_id: agent.id, limit: 20, stats_observed: true }, signal), [api, agent.id]);
  const detail = useAdminResource(loadAgent, live ? pollMs : undefined);
  // The stats consumer can observe the last outcomes after the scenario returns.
  const payments = useAdminResource(loadPayments, pollMs);
  const budget = detail.data?.budget ?? agent.reset?.budget;
  const policy: (AgentPolicy & { per_tx_max?: string | null }) | undefined = detail.data?.policy ?? agent.reset?.policy;
  const perPurchaseMax = policy && ("per_purchase_max" in policy ? policy.per_purchase_max : policy.per_tx_max);
  const name = detail.data?.name ?? agent.name;

  return (
    <>
      <section className={styles.panel} aria-labelledby="demo-budget">
        <div className={styles.row}>
          <h2 id="demo-budget">Demo agent budget</h2>
          {name && <Link href={`/agents/${encodeURIComponent(agent.id)}`}>{name}</Link>}
        </div>
        {detail.error && <ResourceError error={detail.error} retry={detail.refresh} />}
        {detail.loading && !budget && <p role="status">Loading demo budget…</p>}
        {budget ? (
          <>
            {!detail.data?.budget && <p className={demoStyles.note}>Budget at reset</p>}
            <BudgetSummary budget={budget} />
          </>
        ) : detail.data && <p>Budget figures are unavailable from the API.</p>}
        {policy && (
          <dl className={styles.definitions}>
            <dt>Per-purchase max</dt><dd>{perPurchaseMax == null ? "No limit" : <Money units={perPurchaseMax} />}</dd>
            <dt>Daily limit (UTC)</dt><dd>{policy.daily_limit == null ? "No limit" : <Money units={policy.daily_limit} />}</dd>
          </dl>
        )}
      </section>
      {children}
      <section className={styles.stack}>
        <div className={styles.row}>
          <h2>Live payment feed</h2>
          {agent.scenario && <span>{agent.scenario}</span>}
        </div>
        {payments.error && <ResourceError error={payments.error} retry={payments.refresh} />}
        <PaymentTable caption="Demo payments" showAgent={false} agents={noAgentNames} services={serviceNames}
          state={payments.data ? { kind: "ready", rows: payments.data.data } :
            payments.error ? { kind: "error", message: "Demo payments are unavailable." } : { kind: "loading" }} />
      </section>
    </>
  );
}
