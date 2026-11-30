"use client";

import Link from "next/link";
import { useCallback, useMemo, useState } from "react";
import { AdminGate } from "../../../components/AdminSession";
import { BudgetBar } from "../../../components/BudgetBar";
import { Hash } from "../../../components/Hash";
import { Money } from "../../../components/Money";
import { PaymentTable, UtcTime } from "../../../components/PaymentTable";
import { ResourceError } from "../../../components/ResourceError";
import { capabilityUnavailable } from "../../../lib/agents";
import { ApiError, type AdminApi, type AgentPolicy } from "../../../lib/api";
import type { Agent, Budget } from "../../../lib/api-types";
import { useAdminMutation } from "../../../lib/useAdminMutation";
import { useAdminResource } from "../../../lib/useAdminResource";
import styles from "../../../components/dashboard.module.css";
import { AgentStatus } from "../agent-status";
import agentStyles from "../agents.module.css";
import { FundingDialog } from "./funding-dialog";

const noAgentNames = new Map<string, string>();

export function AgentDetailScreen({ id }: { id: string }) {
  return (
    <div className={styles.stack}>
      <Link href="/agents">Back to agents</Link>
      <AdminGate>{(api) => <AgentDetail key={id} api={api} id={id} />}</AdminGate>
    </div>
  );
}

function AgentDetail({ api, id }: { api: AdminApi; id: string }) {
  const load = useCallback((signal: AbortSignal) => api.getAgent(id, signal), [api, id]);
  const detail = useAdminResource(load);
  const mutation = useAdminMutation();
  const [lastFunded, setLastFunded] = useState<Budget>();
  const [funded, setFunded] = useState(false);
  const agent = detail.data;

  function changeStatus(agent: Agent) {
    const next = agent.status === "active" ? "paused" : "active";
    void mutation.run(async (signal) => {
      try {
        return await api.setAgentStatus(id, next, agent.version, signal);
      } catch (error) {
        if (error instanceof ApiError && error.code === "version_conflict") {
          try {
            const current = await api.getAgent(id, signal);
            if (!signal.aborted) detail.setData(current);
          } catch {
            if (!signal.aborted) detail.refresh();
          }
        }
        throw error;
      }
    }, (updated) => detail.setData({ ...agent, ...updated }));
  }

  return (
    <>
      <div className={styles.row}>
        <h1>{agent?.name ?? "Agent detail"}</h1>
        {agent && (
          <div className={agentStyles.actions}>
            <AgentStatus status={agent.status} />
            <FundingDialog api={api} id={id} disabled={mutation.pending} onFunded={(budget) => {
              setFunded(true);
              if (budget) {
                setLastFunded(budget);
                if (agent.budget) detail.setData({ ...agent, budget });
              }
              detail.refresh();
            }} />
            <button className={styles.button} type="button" disabled={mutation.pending} onClick={() => changeStatus(agent)}>
              {mutation.pending ? "Updating…" : agent.status === "active" ? "Pause agent" : "Resume agent"}
            </button>
          </div>
        )}
      </div>

      {detail.loading && <p role="status">Loading agent…</p>}
      {detail.error && <ResourceError error={detail.error} retry={detail.refresh} />}
      {mutation.error && <ResourceError error={mutation.error} />}
      {funded && <p role="status">Sandbox budget funded.</p>}
      {agent && (
        <>
          <div className={styles.detailGrid}>
            <section className={styles.panel} aria-labelledby="agent-identity">
              <h2 id="agent-identity">Identity</h2>
              <dl className={styles.definitions}>
                <dt>Agent ID</dt><dd><Hash value={agent.id} label="agent ID" /></dd>
                <dt>Wallet</dt><dd><Hash value={agent.wallet_address} label="wallet address" /></dd>
                <dt>Network</dt><dd>Base Sepolia</dd>
                <dt>Created (UTC)</dt><dd><UtcTime value={agent.created_at} /></dd>
              </dl>
            </section>
            <AgentBudget budget={agent.budget ?? lastFunded} fromFunding={!agent.budget && Boolean(lastFunded)} />
          </div>
          <section className={styles.panel} aria-labelledby="agent-policy">
            <h2 id="agent-policy">Spending policy</h2>
            <AgentPolicyResource api={api} id={id} fallback={agent.policy} />
          </section>
          <RecentPayments api={api} id={id} />
        </>
      )}
    </>
  );
}

function AgentBudget({ budget, fromFunding }: { budget?: Budget; fromFunding: boolean }) {
  return (
    <section className={styles.panel} aria-labelledby="agent-budget">
      <h2 id="agent-budget">Budget</h2>
      {budget ? (
        <>
          {fromFunding && <p>Last funding response</p>}
          <dl className={agentStyles.budgetMetrics}>
            <div><dt>Limit</dt><dd><Money units={budget.limit} /></dd></div>
            <div><dt>Spent</dt><dd><Money units={budget.spent} /></dd></div>
            <div><dt>Reserved</dt><dd><Money units={budget.reserved} /></dd></div>
            <div><dt>Available</dt><dd><Money units={budget.available} /></dd></div>
          </dl>
          <BudgetBar budget={budget} />
        </>
      ) : <p>Budget figures are unavailable from this backend.</p>}
    </section>
  );
}

function PolicyValues({ policy }: { policy: AgentPolicy }) {
  return (
    <dl className={styles.definitions}>
      <dt>Per-purchase max</dt><dd>{policy.per_purchase_max == null ? "No limit" : <Money units={policy.per_purchase_max} />}</dd>
      <dt>Daily limit (UTC)</dt><dd>{policy.daily_limit == null ? "No limit" : <Money units={policy.daily_limit} />}</dd>
    </dl>
  );
}

function AgentPolicyResource({ api, id, fallback }: { api: AdminApi; id: string; fallback?: AgentPolicy }) {
  const load = useCallback((signal: AbortSignal) => api.getPolicy(id, signal), [api, id]);
  const policy = useAdminResource(load);
  if (policy.data) return <PolicyValues policy={policy.data} />;
  if (policy.error && !capabilityUnavailable(policy.error)) {
    return <ResourceError error={policy.error} retry={policy.refresh} />;
  }
  if (fallback) return <PolicyValues policy={fallback} />;
  return policy.loading ? <p role="status">Loading spending policy…</p> : <p>Spending policy is unavailable from this backend.</p>;
}

function RecentPayments({ api, id }: { api: AdminApi; id: string }) {
  const loadPayments = useCallback((signal: AbortSignal) => api.listPayments({ agent_id: id, limit: 20 }, signal), [api, id]);
  const loadServices = useCallback((signal: AbortSignal) => api.listServices(signal), [api]);
  const payments = useAdminResource(loadPayments);
  const services = useAdminResource(loadServices);
  const names = useMemo(() => new Map(services.data?.data.map(({ id, name }) => [id, name])), [services.data]);

  return (
    <section className={styles.stack}>
      <h2>Recent payments</h2>
      {payments.error && !capabilityUnavailable(payments.error) && <ResourceError error={payments.error} retry={payments.refresh} />}
      <PaymentTable
        caption="Recent payments"
        showAgent={false}
        agents={noAgentNames}
        services={names}
        state={payments.data ? { kind: "ready", rows: payments.data.data } :
          payments.error ? { kind: "error", message: "Recent payments are unavailable." } : { kind: "loading" }}
      />
    </section>
  );
}
