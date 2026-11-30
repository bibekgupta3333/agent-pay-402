"use client";

import { createContext, useContext, useRef, useState, type FormEvent, type ReactNode } from "react";
import { ApiError, createAdminApi, type AdminApi } from "../lib/api";
import { ErrorBanner } from "./ErrorBanner";
import styles from "./dashboard.module.css";

type Session = { id: symbol; api: AdminApi };
type SessionState = { session: Session | null; expired?: boolean };

const AdminContext = createContext<{
  state: SessionState;
  connect: (token: string) => Promise<void>;
  signOut: () => void;
} | null>(null);

export function AdminSession({ children }: { children: ReactNode }) {
  const [state, setState] = useState<SessionState>({ session: null });

  async function connect(token: string) {
    const baseUrl = process.env.NEXT_PUBLIC_AGENTPAY_API_URL || "http://localhost:8080";
    const url = new URL(baseUrl);
    if (url.protocol === "http:" && !["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)) {
      throw new Error("The AgentPay API must use HTTPS or a local loopback address.");
    }

    const id = Symbol();
    const api = createAdminApi({
      baseUrl,
      token,
      fetch: async (input, init) => {
        const response = await fetch(input, init);
        if (response.status === 401) {
          setState((current) => current.session?.id === id ? { session: null, expired: true } : current);
        }
        return response;
      },
    });

    await api.listAgents({ limit: 1 });
    setState({ session: { id, api } });
  }

  return (
    <AdminContext.Provider value={{ state, connect, signOut: () => setState({ session: null }) }}>
      {children}
    </AdminContext.Provider>
  );
}

function useAdminSession() {
  const context = useContext(AdminContext);
  if (!context) throw new Error("Admin session provider is missing.");
  return context;
}

export function useAdminApi() {
  return useAdminSession().state.session?.api;
}

export function SignOut() {
  const { state, signOut } = useAdminSession();
  if (!state.session) return null;
  return <button type="button" className={styles.button} onClick={signOut}>Sign out</button>;
}

export function AdminGate({ children }: { children: (api: AdminApi) => ReactNode }) {
  const { state } = useAdminSession();
  return state.session ? children(state.session.api) : <SignIn expired={state.expired} />;
}

function SignIn({ expired }: { expired?: boolean }) {
  const { connect } = useAdminSession();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();
  const tokenInput = useRef<HTMLInputElement>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending) return;
    const form = event.currentTarget;
    const token = tokenInput.current?.value ?? "";
    form.reset();
    setPending(true);
    setError(undefined);
    try {
      await connect(token);
    } catch (problem) {
      setError(problem);
    } finally {
      setPending(false);
    }
  }

  return (
    <section className={`${styles.panel} ${styles.signIn}`} aria-labelledby="admin-sign-in">
      <h2 id="admin-sign-in">Admin access</h2>
      {expired && <p role="status">Your admin session expired. Sign in again to continue.</p>}
      {error instanceof ApiError ? <ErrorBanner error={error} /> : Boolean(error) &&
        <p role="alert">{error instanceof Error ? error.message : "Could not sign in."}</p>}
      <form method="post" onSubmit={submit}>
        <label htmlFor="admin-token">Admin token</label>
        <input id="admin-token" ref={tokenInput} type="password" required autoComplete="off" disabled={pending} />
        <button className={styles.button} type="submit" disabled={pending}>{pending ? "Signing in…" : "Sign in"}</button>
      </form>
    </section>
  );
}
