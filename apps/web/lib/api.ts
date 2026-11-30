import type {
  AdminService, Agent, AgentFilters, AgentRegistration, AgentStatus, AtomicUnits, Budget,
  DailyVolume, DemoReset, DemoRun, DemoScenario, LedgerPosting, OverviewStats,
  Page, Payment, PaymentDetail, PaymentEvent, PaymentFilters, Policy, ProblemDetails,
} from "./api-types";

// The shared Policy field rename can land independently of this wire contract.
export type AgentPolicy = Pick<Policy, "daily_limit"> & { per_purchase_max?: AtomicUnits | null };

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number | null,
    readonly code: string,
    readonly requestId?: string,
    readonly problem?: ProblemDetails,
    readonly retryAfter?: string,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

type AdminApiOptions = {
  baseUrl: string;
  token: string;
  fetch?: typeof fetch;
};

type RequestOptions = {
  method?: "GET" | "POST" | "PATCH" | "PUT";
  query?: Record<string, string | number | boolean | undefined>;
  body?: object;
  headers?: Record<string, string>;
  signal?: AbortSignal;
};

function pathSegment(value: string) {
  if (!value || value === "." || value === "..") throw new TypeError("Invalid API path segment.");
  return encodeURIComponent(value);
}

function responseMediaType(response: Response) {
  return response.headers.get("Content-Type")?.split(";", 1)[0].trim().toLowerCase();
}

function wasAborted(error: unknown, signal?: AbortSignal) {
  return signal?.aborted || (error instanceof Error && error.name === "AbortError");
}

async function readProblem(response: Response, signal?: AbortSignal): Promise<ProblemDetails | undefined> {
  if (responseMediaType(response) !== "application/problem+json") return undefined;

  try {
    const body: unknown = await response.json();
    if (!body || typeof body !== "object" || Array.isArray(body)) return undefined;

    const fields = body as Record<string, unknown>;
    const stringField = (name: string) => typeof fields[name] === "string" ? fields[name] : undefined;
    const errors = Array.isArray(fields.errors) ? fields.errors.filter(
      (item): item is { field: string; message: string } => item != null &&
        typeof item.field === "string" && typeof item.message === "string",
    ) : undefined;

    return {
      type: stringField("type"),
      title: stringField("title"),
      status: typeof fields.status === "number" ? fields.status : undefined,
      code: stringField("code"),
      detail: stringField("detail"),
      instance: stringField("instance"),
      request_id: stringField("request_id"),
      payment_id: stringField("payment_id"),
      reason: stringField("reason"),
      errors,
    };
  } catch (error) {
    if (wasAborted(error, signal)) throw error;
    return undefined;
  }
}

/** The caller supplies the token. Keep a token read from server config on the server. */
export function createAdminApi({ baseUrl, token, fetch: fetchImpl = fetch }: AdminApiOptions) {
  const base = new URL(baseUrl);
  if (!["http:", "https:"].includes(base.protocol) || base.username || base.password) {
    throw new TypeError("The admin API requires an HTTP(S) URL without credentials.");
  }
  if (!token || /\s/.test(token)) throw new TypeError("A valid admin bearer token is required.");

  async function send(path: string, options: RequestOptions = {}) {
    const url = new URL("/v1/admin" + path, base);
    for (const [key, value] of Object.entries(options.query ?? {})) {
      if (value !== undefined) url.searchParams.set(key, String(value));
    }

    const headers = new Headers(options.headers);
    headers.set("Accept", "application/json, application/problem+json");
    headers.set("Authorization", `Bearer ${token}`);
    if (options.body) headers.set("Content-Type", "application/json");

    let response: Response;
    try {
      response = await fetchImpl(url, {
        method: options.method ?? "GET",
        headers,
        body: options.body && JSON.stringify(options.body),
        signal: options.signal,
        cache: "no-store",
        credentials: "omit",
        redirect: "error",
      });
    } catch (error) {
      if (wasAborted(error, options.signal)) throw error;
      throw new ApiError("Could not reach the AgentPay API.", null, "network_error");
    }

    if (!response.ok) {
      const problem = await readProblem(response, options.signal);
      throw new ApiError(
        problem?.detail || problem?.title || `AgentPay API returned HTTP ${response.status}.`,
        response.status,
        problem?.code || "http_error",
        problem?.request_id || response.headers.get("X-Request-Id") || undefined,
        problem,
        response.headers.get("Retry-After") ?? undefined,
      );
    }

    return response;
  }

  async function readJson<T>(response: Response, signal?: AbortSignal): Promise<T> {
    if (responseMediaType(response) === "application/json") {
      try {
        return await response.json() as T;
      } catch (error) {
        if (wasAborted(error, signal)) throw error;
      }
    }

    throw new ApiError("AgentPay API returned an invalid JSON response.", response.status, "invalid_response",
      response.headers.get("X-Request-Id") ?? undefined);
  }

  async function json<T>(path: string, options?: RequestOptions): Promise<T> {
    return readJson<T>(await send(path, options), options?.signal);
  }

  const agentPath = (id: string) => `/agents/${pathSegment(id)}`;
  const paymentPath = (id: string) => `/payments/${pathSegment(id)}`;

  return {
    getOverview: (days = 7, signal?: AbortSignal) =>
      json<OverviewStats>("/stats/overview", { query: { days }, signal }),
    getVolume: (days = 7, signal?: AbortSignal) =>
      json<DailyVolume[]>("/stats/volume", { query: { days }, signal }),
    listAgents: (filters: AgentFilters = {}, signal?: AbortSignal) =>
      json<Page<Agent>>("/agents", { query: filters, signal }),
    getAgent: (id: string, signal?: AbortSignal) =>
      json<Agent>(agentPath(id), { signal }),
    createAgent: (name: string, signal?: AbortSignal) =>
      json<AgentRegistration>("/agents", { method: "POST", body: { name }, signal }),
    setAgentStatus: (id: string, status: AgentStatus, version?: number, signal?: AbortSignal) =>
      json<Agent>(agentPath(id), {
        method: "PATCH",
        body: { status },
        headers: version === undefined ? undefined : { "If-Match": String(version) },
        signal,
      }),
    rotateAgentKey: (id: string, signal?: AbortSignal) =>
      json<{ api_key: string }>(agentPath(id) + "/rotate-key", { method: "POST", signal }),
    async fundAgent(id: string, amount: AtomicUnits, idempotencyKey: string, signal?: AbortSignal) {
      if (!idempotencyKey.trim()) throw new TypeError("An idempotency key is required to fund an agent.");
      const response = await send(agentPath(id) + "/fund", {
        method: "POST",
        body: { amount },
        headers: { "Idempotency-Key": idempotencyKey },
        signal,
      });
      return response.status === 204 ? undefined : readJson<Budget>(response, signal);
    },
    getPolicy: (id: string, signal?: AbortSignal) =>
      json<AgentPolicy>(agentPath(id) + "/policy", { signal }),
    async replacePolicy(id: string, policy: AgentPolicy, signal?: AbortSignal) {
      await send(agentPath(id) + "/policy", { method: "PUT", body: policy, signal });
    },
    listServices: (signal?: AbortSignal) => json<Page<AdminService>>("/services", { signal }),
    listPayments: (filters: PaymentFilters = {}, signal?: AbortSignal) =>
      json<Page<Payment>>("/payments", { query: filters, signal }),
    getPayment: (id: string, signal?: AbortSignal) =>
      json<PaymentDetail>(paymentPath(id), { signal }),
    getPaymentEvents: (id: string, signal?: AbortSignal) =>
      json<PaymentEvent[]>(paymentPath(id) + "/events", { signal }),
    getPaymentLedger: (id: string, signal?: AbortSignal) =>
      json<LedgerPosting[]>(paymentPath(id) + "/ledger", { signal }),
    recheckPayment: (id: string, signal?: AbortSignal) =>
      json<Pick<Payment, "state">>(`/reconciliation/${pathSegment(id)}/recheck`, { method: "POST", signal }),
    resetDemo: (signal?: AbortSignal) =>
      json<DemoReset>("/demo/reset", { method: "POST", signal }),
    runDemoScenario: (name: DemoScenario, signal?: AbortSignal) =>
      json<DemoRun>(`/demo/scenarios/${pathSegment(name)}`, { method: "POST", signal }),
  };
}

export type AdminApi = ReturnType<typeof createAdminApi>;
