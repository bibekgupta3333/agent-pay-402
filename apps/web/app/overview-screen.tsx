"use client";

import Link from "next/link";
import { useCallback, useState } from "react";
import { AdminGate } from "../components/AdminSession";
import { Money } from "../components/Money";
import { PaymentTable } from "../components/PaymentTable";
import { ResourceError } from "../components/ResourceError";
import { VolumeChart } from "../components/VolumeChart";
import type { AdminApi } from "../lib/api";
import { useAdminResource } from "../lib/useAdminResource";
import { usePaymentDirectory } from "../lib/usePaymentDirectory";
import styles from "../components/dashboard.module.css";

const count = new Intl.NumberFormat("en-US");
const refreshMs = 10_000;

export function OverviewScreen() {
  return (
    <>
      <h1>Overview</h1>
      <AdminGate>{(api) => <Overview api={api} />}</AdminGate>
    </>
  );
}

function Overview({ api }: { api: AdminApi }) {
  const [days, setDays] = useState(7);
  const loadStats = useCallback((signal: AbortSignal) => api.getOverview(days, signal), [api, days]);
  const loadVolume = useCallback((signal: AbortSignal) => api.getVolume(days, signal), [api, days]);
  const loadPayments = useCallback((signal: AbortSignal) => api.listPayments({ limit: 10 }, signal), [api]);

  const stats = useAdminResource(loadStats, refreshMs);
  const volume = useAdminResource(loadVolume, refreshMs);
  const payments = useAdminResource(loadPayments, refreshMs);
  const { agentNames, serviceNames } = usePaymentDirectory(api);
  const metrics = stats.data;

  return (
    <div className={styles.stack}>
      <div className={styles.toolbar}>
        <label htmlFor="overview-range">Range</label>
        <select id="overview-range" value={days} onChange={(event) => setDays(parseInt(event.target.value, 10))}>
          {[7, 30, 90].map((range) => <option key={range} value={range}>Last {range} days</option>)}
        </select>
      </div>

      <section aria-label="Key metrics" className={styles.stack}>
        {stats.loading && <p role="status">Loading key metrics…</p>}
        {stats.error && <ResourceError error={stats.error} retry={stats.refresh} />}
        {metrics && (
          <dl className={styles.metrics}>
            <div className={styles.panel}>
              <dt>Total volume</dt>
              <dd><Money units={metrics.volume} /></dd>
            </div>
            <div className={styles.panel}>
              <dt>Transactions</dt>
              <dd>{count.format(metrics.tx_count)}<small>{metrics.success_rate_bps / 100}% success</small></dd>
            </div>
            <div className={styles.panel}>
              <dt>Active agents</dt>
              <dd>{count.format(metrics.active_agents)}<small>of {count.format(metrics.registered_agents)} registered</small></dd>
            </div>
            <div className={styles.panel}>
              <dt>Blocked payments</dt>
              <dd>
                <Link href="/transactions?state=DENIED">{count.format(metrics.blocked_count)} denied</Link>
                <small><Link href="/transactions?state=UNKNOWN">{count.format(metrics.unknown_count)} unknown</Link></small>
              </dd>
            </div>
          </dl>
        )}
      </section>

      <section className={styles.panel} aria-label="Payment volume">
        {volume.loading && <p role="status">Loading payment volume…</p>}
        {volume.error && <ResourceError error={volume.error} retry={volume.refresh} />}
        {volume.data && <VolumeChart points={volume.data} />}
      </section>

      <section className={styles.stack}>
        <div className={styles.row}>
          <h2>Recent transactions</h2>
          <Link href="/transactions">View all transactions</Link>
        </div>
        {payments.error && <ResourceError error={payments.error} retry={payments.refresh} />}
        <PaymentTable
          caption="Recent transactions"
          agents={agentNames}
          services={serviceNames}
          state={payments.data ? { kind: "ready", rows: payments.data.data } :
            payments.error ? { kind: "error", message: "Recent transactions are unavailable." } : { kind: "loading" }}
        />
      </section>
    </div>
  );
}
