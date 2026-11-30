"use client";

import { useCallback, useEffect, useState } from "react";
import { ApiError } from "./api";

type Loader<T> = (signal: AbortSignal) => Promise<T>;
type Snapshot<T> = { load: Loader<T>; data?: T; error?: ApiError };

export function useAdminResource<T>(
  load: Loader<T>,
  pollMs?: number,
  shouldPoll?: (data: T) => boolean,
) {
  const [snapshot, setSnapshot] = useState<Snapshot<T>>();
  const [revision, setRevision] = useState(0);
  const refresh = useCallback(() => setRevision((value) => value + 1), []);

  useEffect(() => {
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let lastData: T | undefined;

    async function run() {
      try {
        lastData = await load(controller.signal);
        if (!controller.signal.aborted) setSnapshot({ load, data: lastData });
      } catch (problem) {
        if (controller.signal.aborted) return;
        const error = problem instanceof ApiError ? problem : new ApiError(
          "Could not load AgentPay data.", null, "load_error",
        );
        setSnapshot((previous) => ({ load, data: previous?.load === load ? previous.data : undefined, error }));
      }
      if (!controller.signal.aborted && pollMs && (!shouldPoll || (lastData !== undefined && shouldPoll(lastData)))) {
        timer = setTimeout(run, pollMs);
      }
    }

    void run();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [load, revision, pollMs, shouldPoll]);

  const setData = useCallback((data: T) => setSnapshot({ load, data }), [load]);
  const current = snapshot?.load === load ? snapshot : undefined;
  return { data: current?.data, error: current?.error, loading: !current, refresh, setData };
}
