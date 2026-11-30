"use client";

import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";
import { AdminGate } from "../../../components/AdminSession";
import { Hash } from "../../../components/Hash";
import { Money } from "../../../components/Money";
import { UtcTime } from "../../../components/PaymentTable";
import { ResourceError } from "../../../components/ResourceError";
import { StatusChip } from "../../../components/StatusChip";
import { Table, type TableColumn } from "../../../components/Table";
import { ApiError, type AdminApi } from "../../../lib/api";
import type { LedgerPosting, PaymentDetail } from "../../../lib/api-types";
import { paymentExplorerUrl, paymentLedgerTotals } from "../../../lib/transactions";
import { useAdminResource } from "../../../lib/useAdminResource";
import styles from "../../../components/dashboard.module.css";

const pollUnknown = (payment: PaymentDetail) => payment.state === "UNKNOWN";
const ledgerColumns: TableColumn<LedgerPosting>[] = [
  { id: "entry", header: "Entry", cell: (row) => row.entry_id },
  { id: "kind", header: "Kind", cell: (row) => row.kind },
  { id: "account", header: "Account", cell: (row) => <code>{row.account}</code> },
  { id: "amount", header: "Amount", align: "right", cell: (row) => <Money units={row.amount} signed /> },
];

export function PaymentDetailScreen({ id, backHref }: { id: string; backHref: string }) {
  return (
    <div className={styles.stack}>
      <div className={styles.row}>
        <h1>Payment detail</h1>
        <Link href={backHref}>Back to transactions</Link>
      </div>
      <AdminGate>{(api) => <Detail key={id} id={id} api={api} />}</AdminGate>
    </div>
  );
}

function Detail({ api, id }: { api: AdminApi; id: string }) {
  const load = useCallback((signal: AbortSignal) => api.getPayment(id, signal), [api, id]);
  const detail = useAdminResource(load, 5_000, pollUnknown);
  const [rechecking, setRechecking] = useState(false);
  const [recheckError, setRecheckError] = useState<ApiError>();
  const recheckRequest = useRef<AbortController | null>(null);

  useEffect(() => () => recheckRequest.current?.abort(), []);

  async function recheck() {
    if (detail.data?.state !== "UNKNOWN" || recheckRequest.current) return;
    const controller = new AbortController();
    recheckRequest.current = controller;
    setRechecking(true);
    setRecheckError(undefined);
    try {
      await api.recheckPayment(id, controller.signal);
      if (!controller.signal.aborted) detail.refresh();
    } catch (problem) {
      if (!controller.signal.aborted) {
        const error = problem instanceof ApiError ? problem : new ApiError(
          "Could not request reconciliation.", null, "recheck_error",
        );
        setRecheckError(error);
        if (error.code === "invalid_state") detail.refresh();
      }
    } finally {
      recheckRequest.current = null;
      if (!controller.signal.aborted) setRechecking(false);
    }
  }

  const payment = detail.data;
  return (
    <>
      {detail.loading && <p role="status">Loading payment…</p>}
      {detail.error && <ResourceError error={detail.error} retry={detail.refresh} />}
      {recheckError && <ResourceError error={recheckError} />}
      {payment && (
        <>
          <section className={`${styles.row} ${styles.panel}`} aria-label="Payment summary">
            <Hash value={payment.id} label="payment ID" />
            <StatusChip status={payment.state} reason={payment.denial_reason ?? payment.failure_reason ?? undefined} />
            <Money units={payment.amount} />
            {payment.state === "UNKNOWN" && (
              <button type="button" className={styles.button} disabled={rechecking} onClick={recheck}>
                {rechecking ? "Rechecking…" : "Recheck"}
              </button>
            )}
          </section>
          {payment.state === "UNKNOWN" && (
            <div className={`${styles.panel} ${styles.reconcile}`} role="status">
              <strong>Waiting for reconciler</strong>
              <p>The payment stays reserved until on-chain evidence determines the outcome.</p>
            </div>
          )}
          <div className={styles.detailGrid}>
            <Timeline payment={payment} />
            <Authorization payment={payment} />
          </div>
          <Ledger postings={payment.ledger} />
        </>
      )}
    </>
  );
}

function Timeline({ payment }: { payment: PaymentDetail }) {
  return (
    <section className={styles.panel} aria-labelledby="payment-timeline">
      <h2 id="payment-timeline">State timeline</h2>
      {payment.events.length === 0 ? <p>No state events recorded.</p> : (
        <ol className={styles.timeline}>
          {payment.events.map(({ to, at, note, event }, index) => (
            <li key={`${at}-${event}-${index}`}>
              <div>
                <StatusChip status={to} />
                <UtcTime value={at} precise />
              </div>
              <p>{note || event}</p>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

function Authorization({ payment }: { payment: PaymentDetail }) {
  const authorization = payment.x402;
  const explorer = paymentExplorerUrl(payment, process.env.NEXT_PUBLIC_AGENTPAY_FACILITATOR);
  return (
    <section className={styles.panel} aria-labelledby="payment-authorization">
      <h2 id="payment-authorization">x402 details</h2>
      {!authorization && <p>No x402 authorization recorded.</p>}
      <dl className={styles.definitions}>
        {authorization && (
          <>
            <dt>Version</dt><dd>x402 v{authorization.version}</dd>
            <dt>Scheme</dt><dd>{authorization.scheme}</dd>
            <dt>Network</dt><dd>{authorization.network}</dd>
            <dt>Amount</dt><dd><Money units={payment.amount} /></dd>
            <dt>Asset</dt><dd><Hash value={authorization.asset} label="asset address" /></dd>
            <dt>Pay to</dt><dd><Hash value={authorization.pay_to} label="recipient address" /></dd>
            <dt>Payer</dt><dd><Hash value={authorization.payer} label="payer address" /></dd>
            <dt>Nonce</dt><dd><Hash value={authorization.nonce} label="authorization nonce" /></dd>
            <dt>Valid after</dt><dd><UtcTime value={authorization.valid_after} /></dd>
            <dt>Valid before</dt><dd><UtcTime value={authorization.valid_before} /></dd>
            {explorer && authorization.tx_hash && (
              <>
                <dt>Tx hash</dt>
                <dd className={styles.stack}>
                  <Hash value={authorization.tx_hash} label="transaction hash" />
                  <a href={explorer} target="_blank" rel="noopener noreferrer">View on Basescan</a>
                </dd>
              </>
            )}
          </>
        )}
        <dt>Idempotency</dt><dd><Hash value={payment.idempotency_key} label="idempotency key" /></dd>
      </dl>
    </section>
  );
}

function Ledger({ postings }: { postings: LedgerPosting[] }) {
  const totals = paymentLedgerTotals(postings);
  return (
    <section className={styles.stack}>
      <h2>Ledger entries</h2>
      <Table
        caption="Ledger entries"
        columns={ledgerColumns}
        rowKey={(row) => `${row.entry_id}:${row.account}`}
        state={{ kind: "ready", rows: postings }}
        emptyMessage="No ledger entries recorded."
      />
      {totals.length > 0 && (
        <footer className={styles.panel}>
          <h3>Entry totals</h3>
          <ul className={styles.entryTotals}>
            {totals.map(({ entry, total }) => (
              <li key={entry}>
                <span>Entry {entry} · <strong className={total !== 0n ? styles.unbalanced : undefined}>
                  {total === 0n ? "Balanced" : "Unbalanced"}
                </strong></span>
                <Money units={total.toString()} signed />
              </li>
            ))}
          </ul>
        </footer>
      )}
    </section>
  );
}
