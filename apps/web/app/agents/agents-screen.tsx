"use client";

import Link from "next/link";
import { useCallback, useState, type FormEvent } from "react";
import { AdminGate } from "../../components/AdminSession";
import { BudgetBar } from "../../components/BudgetBar";
import { Money } from "../../components/Money";
import { UtcTime } from "../../components/PaymentTable";
import { ResourceError } from "../../components/ResourceError";
import { Table, type TableColumn } from "../../components/Table";
import type { AdminApi } from "../../lib/api";
import type { Agent, AgentFilters } from "../../lib/api-types";
import { useAdminResource } from "../../lib/useAdminResource";
import styles from "../../components/dashboard.module.css";
import { AgentStatus } from "./agent-status";
import { RegistrationDialog } from "./registration-dialog";
import agentStyles from "./agents.module.css";

const columns: TableColumn<Agent>[] = [
  { id: "name", header: "Name", cell: (agent) => <Link href={`/agents/${encodeURIComponent(agent.id)}`}>{agent.name}</Link> },
  { id: "status", header: "Status", cell: (agent) => <AgentStatus status={agent.status} /> },
  {
    id: "budget", header: "Budget used / limit",
    cell: ({ budget }) => budget ? (
      <div className={agentStyles.compactBudget}>
        <BudgetBar budget={budget} variant="compact" />
        <div className={agentStyles.budgetAmounts}>
          <Money units={(BigInt(budget.spent) + BigInt(budget.reserved)).toString()} />
          <span aria-hidden="true">/</span>
          <Money units={budget.limit} />
        </div>
      </div>
    ) : "Unavailable",
  },
  { id: "activity", header: "Last activity (UTC)", cell: (agent) => agent.last_activity_at
    ? <UtcTime value={agent.last_activity_at} /> : "—" },
];

export function AgentsScreen() {
  return (
    <>
      <h1>Agents</h1>
      <AdminGate>{(api) => <Agents api={api} />}</AdminGate>
    </>
  );
}

function Agents({ api }: { api: AdminApi }) {
  const [filters, setFilters] = useState<AgentFilters>({});
  const [pages, setPages] = useState<string[]>([]);
  const cursor = pages.at(-1);
  const load = useCallback((signal: AbortSignal) => api.listAgents({ ...filters, cursor, limit: 50 }, signal),
    [api, filters, cursor]);
  const agents = useAdminResource(load);
  const next = agents.data?.next_cursor;
  const nextCursor = next && !pages.includes(next) ? next : undefined;

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const q = String(form.get("q") ?? "").trim() || undefined;
    const status = form.get("status");
    setPages([]);
    setFilters({ q, status: status === "active" || status === "paused" ? status : undefined });
  }

  return (
    <div className={styles.stack}>
      <div className={styles.row}>
        <form className={`${styles.filters} ${agentStyles.search}`} aria-label="Agent filters" onSubmit={apply}>
          <label className={styles.filterField}>Name prefix<input name="q" type="search" /></label>
          <div className={styles.filterField}>
            <label htmlFor="agent-status-filter">Status</label>
            <select id="agent-status-filter" name="status">
              <option value="">All statuses</option>
              <option value="active">Active</option>
              <option value="paused">Paused</option>
            </select>
          </div>
          <button className={styles.button} type="submit">Apply filters</button>
        </form>
        <RegistrationDialog api={api} onCreated={agents.refresh} />
      </div>
      {agents.error && <ResourceError error={agents.error} retry={agents.refresh} />}
      <Table
        caption="Agents"
        columns={columns}
        state={agents.data ? { kind: "ready", rows: agents.data.data } :
          agents.error ? { kind: "error", message: "Agents are unavailable." } : { kind: "loading" }}
        rowKey={(agent) => agent.id}
        emptyMessage="No agents found."
      />
      {(cursor || nextCursor) && (
        <nav className={styles.pagination} aria-label="Agent pages">
          {cursor && <button className={styles.button} type="button" onClick={() => setPages((history) => history.slice(0, -1))}>Previous</button>}
          {nextCursor && <button className={styles.button} type="button" onClick={() => setPages((history) => [...history, nextCursor])}>Next</button>}
        </nav>
      )}
    </div>
  );
}
