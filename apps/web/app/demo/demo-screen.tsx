"use client";

import { useCallback, useMemo, useState } from "react";
import { AdminGate } from "../../components/AdminSession";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { ErrorBanner } from "../../components/ErrorBanner";
import { StatusChip } from "../../components/StatusChip";
import type { AdminApi } from "../../lib/api";
import { runStatus, scenarios } from "../../lib/demo";
import { useAdminResource } from "../../lib/useAdminResource";
import styles from "../../components/dashboard.module.css";
import { DemoAgentPanel, LiveDemoAgent } from "./demo-agent";
import { useDemoOperations } from "./demo-session";
import { ScenarioCard } from "./scenario-card";
import demoStyles from "./demo.module.css";

export function DemoScreen() {
  return (
    <div className={styles.stack}>
      <h1>Demo</h1>
      <AdminGate>{(api) => <Demo api={api} />}</AdminGate>
    </div>
  );
}

function Demo({ api }: { api: AdminApi }) {
  const [resetOpen, setResetOpen] = useState(false);
  const { active, before, selected, results, unavailable, pending, error, clearError, run, reset } = useDemoOperations();
  const loadServices = useCallback((signal: AbortSignal) => api.listServices(signal), [api]);
  const catalog = useAdminResource(loadServices);
  const serviceNames = useMemo(() => new Map(catalog.data?.data.map(({ id, name }) => [id, name])), [catalog.data]);
  const busy = pending || resetOpen || unavailable;
  const facilitator = process.env.NEXT_PUBLIC_AGENTPAY_FACILITATOR === "public" ? "Base Sepolia (public)" : "mock";

  const passed = Object.values(results).filter((result) => runStatus(result) === "PASS").length;

  const cards = (
    <div className={demoStyles.scenarios}>
      {scenarios.map((scenario) => (
        <ScenarioCard key={scenario.name} {...scenario} result={results[scenario.name]}
          active={active === scenario.name} disabled={busy} run={() => run([scenario.name])} />
      ))}
    </div>
  );

  return (
    <div className={styles.stack}>
      <div className={styles.row}>
        <span className={demoStyles.facilitator}>Facilitator: {facilitator}</span>
        <div className={demoStyles.actions}>
          <button type="button" className={styles.button} onClick={() => {
            clearError();
            setResetOpen(true);
          }} disabled={busy}>Reset demo</button>
          <button type="button" className={styles.button} onClick={() => run(scenarios.map(({ name }) => name))} disabled={busy}>Run all</button>
        </div>
      </div>
      <p className={demoStyles.note}>Sandbox only. Scenarios use the purchase API with a dedicated demo agent.</p>

      <ConfirmDialog
        open={resetOpen}
        title="Reset demo"
        confirmLabel={unavailable ? "Close" : pending ? "Resetting…" : "Confirm reset"}
        cancelLabel={unavailable ? null : "Cancel"}
        pending={pending}
        onCancel={() => setResetOpen(false)}
        onConfirm={() => unavailable ? setResetOpen(false) : reset(() => setResetOpen(false))}
      >
        <p>Pause the current demo agent and create a fresh funded agent. The current results on this page will be cleared.</p>
        {resetOpen && error && <ErrorBanner error={error} />}
      </ConfirmDialog>
      {unavailable && <p role="status">Demo endpoints are unavailable. Enable DEMO_MODE on the sandbox API.</p>}
      {error && !resetOpen && !unavailable && <ErrorBanner error={error} />}
      {active ? (
        <p role="status"><StatusChip status="RUNNING" /> {active}</p>
      ) : Object.keys(results).length > 0 ? (
        <p role="status">{passed} of {scenarios.length} scenarios passed</p>
      ) : null}

      {active && before ? (
        <LiveDemoAgent api={api} before={before} scenario={active} serviceNames={serviceNames}>
          {cards}
        </LiveDemoAgent>
      ) : (
        <DemoAgentPanel api={api} agent={active ? undefined : selected} serviceNames={serviceNames} waiting={Boolean(active)}>
          {cards}
        </DemoAgentPanel>
      )}
    </div>
  );
}
