"use client";

import { createContext, useContext, useState, type ReactNode } from "react";
import { useAdminApi } from "../../components/AdminSession";
import { ApiError, type AdminApi } from "../../lib/api";
import type { DemoRun, DemoScenario } from "../../lib/api-types";
import { listActiveDemoAgents } from "../../lib/demo";
import { useAdminMutation } from "../../lib/useAdminMutation";
import type { DemoAgent } from "./demo-agent";

const DemoOperations = createContext<ReturnType<typeof useOperations> | null>(null);

export function DemoSession({ children, enabled }: { children: ReactNode; enabled: boolean }) {
  const api = useAdminApi();
  return enabled && api ? <ConnectedSession api={api}>{children}</ConnectedSession> : children;
}

function ConnectedSession({ api, children }: { api: AdminApi; children: ReactNode }) {
  const operations = useOperations(api);
  return <DemoOperations.Provider value={operations}>{children}</DemoOperations.Provider>;
}

export function useDemoOperations() {
  const operations = useContext(DemoOperations);
  if (!operations) throw new Error("Demo session provider is missing.");
  return operations;
}

function useOperations(api: AdminApi) {
  const [active, setActive] = useState<DemoScenario>();
  const [before, setBefore] = useState<ReadonlySet<string>>();
  const [selected, setSelected] = useState<DemoAgent>();
  const [results, setResults] = useState<Partial<Record<DemoScenario, DemoRun>>>({});
  const [unavailable, setUnavailable] = useState(false);
  const request = useAdminMutation();

  function run(names: readonly DemoScenario[]) {
    void request.run(async (signal) => {
      try {
        for (const scenario of names) {
          signal.throwIfAborted();
          setActive(scenario);
          setBefore(undefined);

          // The scenario POST names its new agent only when the run finishes.
          // Compare a complete pre-run snapshot with active agents during the run.
          try {
            const previous = await listActiveDemoAgents(api, signal);
            if (!signal.aborted && !previous.next_cursor) setBefore(new Set(previous.data.map(({ id }) => id)));
          } catch (error) {
            if (error instanceof ApiError && error.status === 401) throw error;
          }

          signal.throwIfAborted();
          const result = await api.runDemoScenario(scenario, signal);
          signal.throwIfAborted();
          if (!result.agent_id || result.scenario !== scenario || !Array.isArray(result.checks)) {
            throw new ApiError("The runner returned an invalid scenario result.", null, "invalid_response");
          }
          setResults((previous) => ({ ...previous, [scenario]: result }));
          setSelected({ id: result.agent_id, scenario });
        }
      } finally {
        if (!signal.aborted) {
          setActive(undefined);
          setBefore(undefined);
        }
      }
    });
  }

  function reset(onComplete: () => void) {
    void request.run(async (signal) => {
      try {
        return await api.resetDemo(signal);
      } catch (error) {
        if (!signal.aborted && error instanceof ApiError && error.status === 404) setUnavailable(true);
        throw error;
      }
    }, (result) => {
      setResults({});
      setSelected({ id: result.agent.id, name: result.agent.name, reset: result });
      onComplete();
    });
  }

  return { active, before, selected, results, unavailable, pending: request.pending, error: request.error,
    clearError: request.clearError, run, reset };
}
