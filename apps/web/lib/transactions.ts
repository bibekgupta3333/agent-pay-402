import type { LedgerPosting, PaymentDetail, PaymentFilters, PaymentState } from "./api-types";

export const paymentStates = [
  "CREATED", "APPROVED", "RESERVED", "SIGNED", "SUBMITTED", "SETTLED", "DENIED", "UNKNOWN", "FAILED",
] as const satisfies readonly PaymentState[];

export function isPaymentState(value: string | null): value is PaymentState {
  return paymentStates.some((state) => state === value);
}

const datePattern = /^\d{4}-\d{2}-\d{2}$/;
const timestampPattern = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$/;

function isCalendarDate(date: string) {
  if (!datePattern.test(date)) return false;
  const time = new Date(date + "T00:00:00Z");
  return !isNaN(time.getTime()) && time.toISOString().slice(0, 10) === date;
}

export function timestampFilter(value: string | null, edge: "from" | "to") {
  if (!value) return undefined;
  if (isCalendarDate(value)) return value + (edge === "from" ? "T00:00:00Z" : "T23:59:59.999999999Z");
  if (timestampPattern.test(value) && isCalendarDate(value.slice(0, 10)) && !isNaN(Date.parse(value))) {
    return value;
  }
  return undefined;
}

export function readTransactionFilters(params: Pick<URLSearchParams, "get">): PaymentFilters {
  const state = params.get("state");
  return {
    state: isPaymentState(state) ? state : undefined,
    agent_id: params.get("agent_id") || undefined,
    service_id: params.get("service_id") || undefined,
    from: timestampFilter(params.get("from"), "from"),
    to: timestampFilter(params.get("to"), "to"),
    cursor: params.get("cursor") || undefined,
  };
}

export function transactionSearch(filters: PaymentFilters) {
  const query = new URLSearchParams();
  for (const key of ["state", "agent_id", "service_id", "from", "to", "cursor"] as const) {
    const value = filters[key];
    if (value) query.set(key, value);
  }
  return query.size ? "?" + query : "";
}

export function paymentLedgerTotals(postings: readonly LedgerPosting[]) {
  const totals = new Map<number, bigint>();
  for (const { entry_id, amount } of postings) {
    totals.set(entry_id, (totals.get(entry_id) ?? 0n) + BigInt(amount));
  }
  return Array.from(totals, ([entry, total]) => ({ entry, total }));
}

export function paymentExplorerUrl(payment: PaymentDetail, facilitator: string | undefined) {
  const authorization = payment.x402;
  if (facilitator !== "public" || payment.state !== "SETTLED" ||
      authorization?.network !== "eip155:84532" || !authorization.tx_hash ||
      !/^0x[0-9a-f]{64}$/i.test(authorization.tx_hash)) return undefined;
  return `https://sepolia.basescan.org/tx/${authorization.tx_hash}`;
}
