import { expect, test, vi } from "vitest";
import { createAdminApi } from "./api";
import type { LedgerPosting, PaymentDetail } from "./api-types";
import { paymentExplorerUrl, paymentLedgerTotals, readTransactionFilters, transactionSearch } from "./transactions";

test("converts UTC date filters to RFC 3339, preserving a shareable opaque cursor", () => {
  const query = new URLSearchParams({
    state: "DENIED", agent_id: "agent&special", service_id: "service",
    from: "2026-11-21", to: "2026-11-28", cursor: "opaque+cursor/next=",
  });
  const filters = readTransactionFilters(query);
  expect(filters).toMatchObject({
    state: "DENIED", agent_id: "agent&special", service_id: "service",
    from: "2026-11-21T00:00:00Z", to: "2026-11-28T23:59:59.999999999Z", cursor: "opaque+cursor/next=",
  });
  expect(readTransactionFilters(new URLSearchParams(transactionSearch(filters)))).toEqual(filters);
});

test("ignores invalid status and calendar dates while retaining valid timestamp offsets", () => {
  const query = new URLSearchParams({
    state: "closed", from: "2026-02-30", to: "2026-11-28T01:00:00+01:00",
  });
  expect(readTransactionFilters(query)).toMatchObject({
    state: undefined, from: undefined, to: "2026-11-28T01:00:00+01:00",
  });
});

test("sums signed postings exactly per entry, including amounts above the safe integer range", () => {
  const entries: LedgerPosting[] = [
    { entry_id: 812, kind: "reserve", account: "available", amount: "-9007199254740993" },
    { entry_id: 812, kind: "reserve", account: "reserved", amount: "9007199254740993" },
    { entry_id: 813, kind: "settle", account: "reserved", amount: "-9007199254740993" },
    { entry_id: 813, kind: "settle", account: "spent", amount: "9007199254740992" },
  ];
  expect(paymentLedgerTotals(entries)).toEqual([{ entry: 812, total: 0n }, { entry: 813, total: -1n }]);
  expect(paymentLedgerTotals([])).toEqual([]);
});

const txHash = "0x" + "c".repeat(64);
const payment: PaymentDetail = {
  id: "pay", agent_id: "agent", service_id: "svc", state: "SETTLED", amount: "50000",
  created_at: "2026-11-28T14:02:10Z", updated_at: "2026-11-28T14:02:11Z", version: 7,
  decision: "allow", denial_reason: null, failure_reason: null, idempotency_key: "fixture",
  x402: {
    version: 2, scheme: "exact", network: "eip155:84532", asset: "asset", pay_to: "recipient",
    payer: "payer", nonce: "nonce", tx_hash: txHash, valid_after: "", valid_before: "",
  },
  events: [], ledger: [],
};

test("links only a settled Base Sepolia public-facilitator hash", () => {
  expect(paymentExplorerUrl(payment, "public")).toBe(`https://sepolia.basescan.org/tx/${txHash}`);
  expect(paymentExplorerUrl(payment, "mock")).toBeUndefined();
  expect(paymentExplorerUrl(payment, undefined)).toBeUndefined();
  expect(paymentExplorerUrl({ ...payment, state: "DENIED" }, "public")).toBeUndefined();
  expect(paymentExplorerUrl({ ...payment, x402: null }, "public")).toBeUndefined();
  expect(paymentExplorerUrl({ ...payment, x402: { ...payment.x402!, tx_hash: "wrong" } }, "public")).toBeUndefined();
});

test("requests payment details and recheck separately via the authenticated contract", async () => {
  const fetch = vi.fn<typeof globalThis.fetch>()
    .mockResolvedValueOnce(Response.json(payment))
    .mockResolvedValueOnce(Response.json({ state: "UNKNOWN" }));
  const api = createAdminApi({ baseUrl: "http://localhost:8080", token: "fixture", fetch });
  await expect(api.getPayment("pay")).resolves.toEqual(payment);
  await expect(api.recheckPayment("pay")).resolves.toEqual({ state: "UNKNOWN" });

  expect(fetch.mock.calls.map(([url, options]) => [new URL(String(url)).pathname, options?.method]))
    .toEqual([["/v1/admin/payments/pay", "GET"], ["/v1/admin/reconciliation/pay/recheck", "POST"]]);
  expect(fetch.mock.calls.every(([, options]) => new Headers(options?.headers).get("Authorization") === "Bearer fixture")).toBe(true);
});
