"use client";

import { useCallback, useMemo } from "react";
import { ApiError, type AdminApi } from "./api";
import type { Agent } from "./api-types";
import { useAdminResource } from "./useAdminResource";

export function usePaymentDirectory(api: AdminApi) {
  const loadAgents = useCallback(async (signal: AbortSignal) => {
    const agents: Agent[] = [];
    const visited = new Set<string>();
    let cursor: string | undefined;
    do {
      signal.throwIfAborted();
      const page = await api.listAgents({ cursor, limit: 200 }, signal);
      agents.push(...page.data);
      cursor = page.next_cursor ?? undefined;
      if (cursor && visited.has(cursor)) {
        throw new ApiError("The agent list returned a repeated cursor.", null, "invalid_response");
      }
      if (cursor) visited.add(cursor);
    } while (cursor);
    return agents;
  }, [api]);
  const loadServices = useCallback(async (signal: AbortSignal) => (await api.listServices(signal)).data, [api]);

  const agents = useAdminResource(loadAgents);
  const services = useAdminResource(loadServices);
  return {
    agents,
    services,
    agentNames: useMemo(() => new Map(agents.data?.map(({ id, name }) => [id, name])), [agents.data]),
    serviceNames: useMemo(() => new Map(services.data?.map(({ id, name }) => [id, name])), [services.data]),
  };
}
