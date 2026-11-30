"use client";

import { useState } from "react";
import { ConfirmDialog } from "../../../components/ConfirmDialog";
import { ErrorBanner } from "../../../components/ErrorBanner";
import { capabilityUnavailable, parseFundingAmount } from "../../../lib/agents";
import type { AdminApi } from "../../../lib/api";
import type { Budget } from "../../../lib/api-types";
import { useAdminMutation } from "../../../lib/useAdminMutation";
import styles from "../../../components/dashboard.module.css";

export function FundingDialog({
  api, id, disabled, onFunded,
}: {
  api: AdminApi;
  id: string;
  disabled: boolean;
  onFunded: (budget?: Budget) => void;
}) {
  const [key, setKey] = useState<string>();
  const [value, setValue] = useState("");
  const [attempted, setAttempted] = useState(false);
  const [invalid, setInvalid] = useState(false);
  const [unavailable, setUnavailable] = useState(false);
  const request = useAdminMutation();
  const unsupported = request.error && capabilityUnavailable(request.error);
  const units = parseFundingAmount(value);

  function close() {
    if (unsupported) setUnavailable(true);
    setKey(undefined);
    setValue("");
    setInvalid(false);
    setAttempted(false);
    request.clearError();
  }

  function confirm() {
    if (unsupported) {
      close();
      return;
    }
    if (!key || request.pending) return;
    if (!units) {
      setInvalid(true);
      return;
    }

    setAttempted(true);
    void request.run((signal) => api.fundAgent(id, units, key, signal), (budget) => {
      close();
      onFunded(budget);
    });
  }

  return (
    <>
      {unavailable ? <span>Top-ups unavailable</span> : (
        <button type="button" disabled={disabled} className={styles.button} onClick={() => setKey(crypto.randomUUID())}>
          Top up budget
        </button>
      )}
      <ConfirmDialog
        open={Boolean(key)}
        title="Top up sandbox budget"
        confirmLabel={unsupported ? "Close" : request.pending ? "Funding…" : request.error ? "Retry top-up" : "Confirm top-up"}
        cancelLabel={unsupported ? null : "Cancel"}
        pending={request.pending}
        onCancel={close}
        onConfirm={confirm}
      >
        {unsupported ? (
          <p role="status">This backend does not offer sandbox funding for this agent.</p>
        ) : (
          <form className={styles.stack} onSubmit={(event) => { event.preventDefault(); confirm(); }}>
            <label className={styles.filterField}>
              Amount (USD)
              <input inputMode="decimal" value={value} readOnly={attempted} onChange={(event) => {
                setValue(event.target.value);
                setInvalid(false);
              }} />
            </label>
            {units && <p>{units} atomic USDC units</p>}
            <p>Funding adds sandbox USDC to the available budget and increases the limit.</p>
            {invalid && <p role="alert">Enter a positive USD amount with up to six decimal places and 18 atomic digits.</p>}
            {request.error && (
              <>
                <ErrorBanner error={request.error} />
                <p>Retrying sends the same top-up. Check the budget before starting another one.</p>
              </>
            )}
          </form>
        )}
      </ConfirmDialog>
    </>
  );
}
