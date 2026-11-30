/** Integer atomic USDC units as sent by the API. Ledger amounts may be signed. */
export type AtomicUnits = string;

export type Page<T> = {
  data: T[];
  next_cursor: string | null;
};

export type AgentStatus = "active" | "paused";

export type Budget = {
  limit: AtomicUnits;
  spent: AtomicUnits;
  reserved: AtomicUnits;
  available: AtomicUnits;
};

export type Policy = {
  per_purchase_max?: AtomicUnits | null;
  daily_limit?: AtomicUnits | null;
};

export type AgentIdentity = {
  id: string;
  name: string;
  status: AgentStatus;
};

export type Agent = AgentIdentity & {
  version: number;
  wallet_address: string;
  created_at: string;
  updated_at: string;
  // These projections are returned by the agent detail endpoint.
  budget?: Budget;
  policy?: Policy;
  recent_payments?: Payment[];
  last_activity_at?: string | null;
};

export type AgentRegistration = {
  agent: Agent;
  wallet_address: string;
  api_key: string;
};

export type AgentFilters = {
  status?: AgentStatus;
  q?: string;
  cursor?: string;
  limit?: number;
};

export type AdminService = {
  id: string;
  name: string;
  description: string;
  method: string;
  gateway_url: string;
  gateway_path: string;
  upstream_url: string;
  price: AtomicUnits;
  network: string;
  asset: string;
  pay_to: string;
  merchant: { id: string; name: string };
};

export type PaymentState =
  | "CREATED" | "APPROVED" | "RESERVED" | "SIGNED" | "SUBMITTED"
  | "SETTLED" | "DENIED" | "UNKNOWN" | "FAILED";

export type PaymentFilters = {
  state?: PaymentState;
  agent_id?: string;
  stats_observed?: boolean;
  service_id?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
};

export type Payment = {
  id: string;
  agent_id: string;
  service_id: string;
  state: PaymentState;
  amount: AtomicUnits;
  created_at: string;
  denial_reason?: string | null;
};

export type PaymentEvent = {
  from: PaymentState | null;
  to: PaymentState;
  event: string;
  at: string;
  note?: string;
};

export type LedgerPosting = {
  entry_id: number;
  kind: string;
  account: string;
  amount: AtomicUnits;
  at?: string;
};

export type PaymentAuthorization = {
  version: number;
  scheme: string;
  network: string;
  asset: string;
  pay_to: string;
  payer: string;
  nonce: string;
  valid_after: string;
  valid_before: string;
  tx_hash: string | null;
};

export type PaymentDetail = Payment & {
  decision: "allow" | "deny" | null;
  denial_reason: string | null;
  failure_reason: string | null;
  idempotency_key: string;
  x402: PaymentAuthorization | null;
  events: PaymentEvent[];
  ledger: LedgerPosting[];
  version: number;
  updated_at: string;
};

export type OverviewStats = {
  days: number;
  volume: AtomicUnits;
  tx_count: number;
  success_rate_bps: number;
  active_agents: number;
  registered_agents: number;
  blocked_count: number;
  unknown_count: number;
};

export type DailyVolume = {
  /** UTC date in YYYY-MM-DD form. */
  date: string;
  volume: AtomicUnits;
  tx_count: number;
};

export type DemoScenario =
  | "research-agent"
  | "duplicate-retry"
  | "concurrent-burst"
  | "settlement-timeout";

export type DemoReset = {
  agent: AgentIdentity;
  budget: Budget;
  // The demo reset projection uses the wireframe field name.
  policy: { per_tx_max: AtomicUnits; daily_limit: AtomicUnits };
  previous_agent_id: string | null;
};

export type DemoRun = {
  run_id: string;
  scenario: DemoScenario;
  agent_id: string;
  started_at: string;
  finished_at: string;
  passed: boolean;
  steps: { n: number; action: string; detail: string; result: unknown }[];
  checks: { name: string; expected: string; actual: string; passed: boolean; invariant: string | null }[];
};

export type ProblemDetails = {
  type?: string;
  title?: string;
  status?: number;
  code?: string;
  detail?: string;
  instance?: string;
  request_id?: string;
  errors?: { field: string; message: string }[];
  payment_id?: string;
  reason?: string;
};
