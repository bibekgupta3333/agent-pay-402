"use client";

import { useEffect, useRef, useState } from "react";
import { ApiError } from "./api";

export function useAdminMutation() {
  const current = useRef<AbortController | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<ApiError>();

  useEffect(() => () => current.current?.abort(), []);

  async function run<T>(request: (signal: AbortSignal) => Promise<T>, receive?: (value: T) => void) {
    if (current.current) return;
    const controller = new AbortController();
    current.current = controller;
    setPending(true);
    setError(undefined);
    try {
      const value = await request(controller.signal);
      if (!controller.signal.aborted) receive?.(value);
    } catch (problem) {
      if (!controller.signal.aborted) {
        setError(problem instanceof ApiError ? problem : new ApiError(
          "Could not complete the AgentPay request.", null, "request_error",
        ));
      }
    } finally {
      current.current = null;
      if (!controller.signal.aborted) setPending(false);
    }
  }

  return { run, pending, error, clearError: () => setError(undefined) };
}
