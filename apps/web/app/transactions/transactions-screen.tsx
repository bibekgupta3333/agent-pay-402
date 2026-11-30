"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useCallback, useMemo, useState, type FormEvent } from "react";
import { AdminGate } from "../../components/AdminSession";
import { PaymentTable } from "../../components/PaymentTable";
import { ResourceError } from "../../components/ResourceError";
import type { AdminApi } from "../../lib/api";
import { paymentStates, readTransactionFilters, transactionSearch } from "../../lib/transactions";
import { useAdminResource } from "../../lib/useAdminResource";
import { usePaymentDirectory } from "../../lib/usePaymentDirectory";
import styles from "../../components/dashboard.module.css";

const path = "/transactions";

export function TransactionsScreen() {
  return <AdminGate>{(api) => <Transactions api={api} />}</AdminGate>;
}

function Transactions({ api }: { api: AdminApi }) {
  const search = useSearchParams();
  const router = useRouter();
  const filters = useMemo(() => readTransactionFilters(search), [search]);
  const [previousPages, setPreviousPages] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const directory = usePaymentDirectory(api);

  const load = useCallback((signal: AbortSignal) => api.listPayments({ ...filters, limit: 50 }, signal), [api, filters]);
  const payments = useAdminResource(load);
  const currentPage = transactionSearch(filters);
  const filterSearch = transactionSearch({ ...filters, cursor: undefined });
  const previousPage = previousPages[currentPage];
  const nextCursor = payments.data?.next_cursor;
  const nextPage = nextCursor && nextCursor !== filters.cursor
    ? transactionSearch({ ...filters, cursor: nextCursor })
    : undefined;

  function apply(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const values = new FormData(event.currentTarget);
    const params = new URLSearchParams();
    for (const name of ["state", "agent_id", "service_id", "from", "to"]) {
      const value = values.get(name);
      if (typeof value === "string" && value.trim()) params.set(name, value.trim());
    }
    const next = readTransactionFilters(params);
    if (next.from && next.to && Date.parse(next.from) > Date.parse(next.to)) {
      setFormError("Choose an end date on or after the start date.");
      return;
    }
    setFormError("");
    router.push(path + transactionSearch(next));
  }

  return (
    <div className={styles.stack}>
      <form key={filterSearch} className={`${styles.panel} ${styles.filters}`} aria-label="Transaction filters" onSubmit={apply}>
        <div className={styles.filterField}>
          <label htmlFor="transaction-state">Status</label>
          <select id="transaction-state" name="state" defaultValue={filters.state ?? ""}>
            <option value="">All statuses</option>
            {paymentStates.map((state) => <option key={state} value={state}>{state}</option>)}
          </select>
        </div>
        <DirectoryFilter name="agent_id" label="Agent" initial={filters.agent_id} options={directory.agentNames} loading={directory.agents.loading} />
        <DirectoryFilter name="service_id" label="Service" initial={filters.service_id} options={directory.serviceNames} loading={directory.services.loading} />
        <label className={styles.filterField}>From (UTC)<input name="from" type="date" defaultValue={utcDate(filters.from)} /></label>
        <label className={styles.filterField}>To (UTC)<input name="to" type="date" defaultValue={utcDate(filters.to)} /></label>
        <button className={styles.button} type="submit">Apply filters</button>
        {filterSearch && <Link href={path} onClick={() => setFormError("")}>Clear filters</Link>}
        {formError && <p className={styles.filterError} role="alert">{formError}</p>}
      </form>

      {directory.agents.error && <ResourceError error={directory.agents.error} retry={directory.agents.refresh} />}
      {directory.services.error && <ResourceError error={directory.services.error} retry={directory.services.refresh} />}
      {payments.error && <ResourceError error={payments.error} retry={payments.refresh} />}
      <PaymentTable
        caption="Transactions"
        agents={directory.agentNames}
        services={directory.serviceNames}
        search={currentPage}
        state={payments.data ? { kind: "ready", rows: payments.data.data } :
          payments.error ? { kind: "error", message: "Transactions are unavailable." } : { kind: "loading" }}
      />
      {(filters.cursor || nextPage) && (
        <nav className={styles.pagination} aria-label="Transaction pages">
          {filters.cursor && (
            <Link href={path + (previousPage ?? filterSearch)}>{previousPage === undefined ? "First page" : "Previous"}</Link>
          )}
          {nextPage && (
            <Link href={path + nextPage} onClick={() => setPreviousPages((pages) => ({ ...pages, [nextPage]: currentPage }))}>
              Next
            </Link>
          )}
        </nav>
      )}
    </div>
  );
}

function utcDate(timestamp: string | undefined) {
  return timestamp ? new Date(timestamp).toISOString().slice(0, 10) : "";
}

function DirectoryFilter({
  name, label, initial, options, loading,
}: {
  name: string;
  label: string;
  initial?: string;
  options: ReadonlyMap<string, string>;
  loading: boolean;
}) {
  const id = `transaction-${name}`;
  return (
    <div className={styles.filterField}>
      <label htmlFor={id}>{label}</label>
      {options.size || loading ? (
        <select id={id} name={name} defaultValue={initial ?? ""} disabled={loading && !initial}>
          <option value="">{loading ? "Loading…" : `All ${label.toLowerCase()}s`}</option>
          {initial && !options.has(initial) && <option value={initial}>{initial}</option>}
          {Array.from(options, ([id, name]) => <option key={id} value={id}>{name}</option>)}
        </select>
      ) : (
        <input id={id} name={name} defaultValue={initial} placeholder={`${label} ID`} />
      )}
    </div>
  );
}
