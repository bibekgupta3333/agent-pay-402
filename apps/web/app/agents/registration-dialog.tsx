"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { ErrorBanner } from "../../components/ErrorBanner";
import { Hash } from "../../components/Hash";
import styles from "../../components/dashboard.module.css";
import type { AdminApi } from "../../lib/api";
import type { AgentRegistration } from "../../lib/api-types";
import { useAdminMutation } from "../../lib/useAdminMutation";

export function RegistrationDialog({ api, onCreated }: { api: AdminApi; onCreated: () => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [created, setCreated] = useState<AgentRegistration>();
  const [invalidName, setInvalidName] = useState(false);
  const reveal = useRef<HTMLParagraphElement>(null);
  const request = useAdminMutation();
  const nameError = request.error?.problem?.errors?.find((error) => error.field === "name")?.message;

  useEffect(() => {
    if (created) reveal.current?.focus();
  }, [created]);

  function close() {
    setOpen(false);
    setCreated(undefined);
    setName("");
    setInvalidName(false);
    request.clearError();
  }

  function confirm() {
    if (created) {
      close();
      return;
    }
    const agentName = name.trim();
    if (!agentName || Array.from(agentName).length > 64 || /\p{Cc}/u.test(agentName)) {
      setInvalidName(true);
      return;
    }

    void request.run((signal) => api.createAgent(agentName, signal), (registration) => {
      setCreated(registration);
      onCreated();
    });
  }

  return (
    <>
      <button className={styles.button} type="button" onClick={() => setOpen(true)}>Register agent</button>
      <ConfirmDialog
        open={open}
        title={created ? "Agent registered" : "Register agent"}
        confirmLabel={created ? "Done" : request.pending ? "Registering…" : "Register"}
        cancelLabel={created ? null : "Cancel"}
        pending={request.pending}
        onCancel={close}
        onConfirm={confirm}
      >
        {created ? (
          <div className={styles.stack}>
            <p ref={reveal} tabIndex={-1}>Copy this API key now. It is shown only once.</p>
            <Hash value={created.api_key} label="agent API key" truncate={false} />
            <Link href={`/agents/${encodeURIComponent(created.agent.id)}`} onClick={close}>View {created.agent.name}</Link>
          </div>
        ) : (
          <form className={styles.stack} onSubmit={(event) => { event.preventDefault(); confirm(); }}>
            <label className={styles.filterField}>
              Agent name
              <input value={name} onChange={(event) => {
                setName(event.target.value);
                setInvalidName(false);
                request.clearError();
              }} disabled={request.pending} />
            </label>
            {invalidName && <p role="alert">Enter a name of 1–64 characters without control characters.</p>}
            {request.error && <ErrorBanner error={request.error} />}
            {nameError && <p>{nameError}</p>}
          </form>
        )}
      </ConfirmDialog>
    </>
  );
}
