# Testing

Status: **Planned** (nothing is built yet). This document says how AgentPay is tested and how we show that money is
safe. It expands **D-35** (testing) and **D-37** (CI) from [design-decisions.md](design-decisions.md), which is
binding. Milestones and exit criteria are in [implementation-roadmap.md](implementation-roadmap.md); the task list is
[WBS.md](../WBS.md).

AgentPay is a learning project. The goal of testing is not coverage numbers; it is evidence for four promises:

1. **No overspend.** An agent never spends more than its budget, even with 1,000 requests at once (D-12).
2. **No double payment.** A retried request never settles twice (D-15, D-16).
3. **No lost money.** The ledger always balances and matches the budget counters (D-09, D-11).
4. **No guessing.** A crash or timeout leaves a payment in a known state that is resumed or reconciled, never released
   on a guess (D-14, D-17, D-18).

Load numbers in §10 are **test targets, not achieved benchmarks**.

---

## 1. Principles

1. **Pure code gets table tests; I/O code gets real dependencies.** The ~30 % functional core (D-30) has no I/O and no
   clock, so it is tested with tables and golden files. Repositories and orchestrators are tested against real
   Postgres, not mocks of SQL.
2. **Time is injected.** Code takes a `clock.Clock` and pure functions take `now` (D-32). Tests never sleep to wait for
   a timeout; they advance a fake clock.
3. **Every safety check must be able to fail.** Each one has a planted failure that proves the test catches the bug it
   exists for (§7). A test that cannot go red proves nothing.
4. **Invariants after everything.** `make audit` (§6) runs after the integration suite, every fault test, the kill
   suite and the load test. A green test with a dirty audit is a red test.
5. **Never retry a red safety test until it is green.** A failed concurrency, fault or audit check is a bug until
   proven otherwise.
6. **Testnet is for evidence, not for testing.** Every automated test runs against `mockfacilitator`. The real chain is
   touched only by the manual smoke test and the daily report (§11).

---

## 2. Test pyramid

```mermaid
flowchart TB
    U["Unit (pure, table-driven, golden files, fuzz seeds)<br/>money · x402 · state machine · policy · ledger builders · HMAC · backoff"]
    I["Integration (real Postgres via compose, build tag integration)<br/>store · migrations · ledger · budgets · idempotency · orchestrator · API"]
    C["Concurrency<br/>1,000-goroutine reservation · same-key idempotency · dispatcher claims"]
    F["Fault injection<br/>mockfacilitator scenarios · failpoint process kills"]
    A["Invariant audit (make audit, INV-1..INV-6)"]
    L["Load (k6, nightly/manual) · Testnet smoke (manual)"]
    U --> I --> C --> F --> L
    A -.-> I
    A -.-> C
    A -.-> F
    A -.-> L
```

| Layer | Location | What it covers | Runs |
|---|---|---|---|
| Unit | `internal/**/*_test.go` | Pure functions and small structs with fakes | Every PR, `-race` |
| Integration | `internal/**/*_integration_test.go`, `//go:build integration` | Real Postgres: migrations, ledger, budgets, payments, idempotency, outbox, HTTP API | Every PR (Postgres service) |
| Concurrency | `test/concurrency/` (`integration` tag) | D-12 reservation, D-15 same-key, D-25 `SKIP LOCKED` | Every PR; `-count=20` nightly |
| Fault | `test/faults/` (`integration` tag) | `mockfacilitator` scenarios, slow upstream, retry storm | Nightly; short subset on PR |
| Process kill | `test/faults/kill_test.go` (`integration,failpoint` tags) | `agentpayd` killed at each crash point, restart, invariants | Nightly |
| Audit | `agentpayd audit` / `make audit` | INV-1..INV-6 over the live database | After every suite above |
| Python | `agent/tests/` (pytest) | Client, research agent, webhook consumer | Every PR |
| Web | `web/**/*.test.ts(x)` | Lint, build, a few component tests | Every PR |
| Load | `test/k6/` | 1,000 VUs, 100,000 payments | Manual / nightly (M6) |
| Testnet smoke | `make testnet-smoke` | One real Base Sepolia payment | Manual, evidence = tx hash |

---

## 3. Unit tests (pure code)

Table-driven, no I/O, no clock, no goroutines unless the unit is about concurrency. `go test -race ./...` must pass.

| Package | What is tested | Tests |
|---|---|---|
| `internal/money` (D-08) | Add/Sub overflow, compare, parse/format round trip, >6 decimals rejected, JSON as decimal string | `TestAmountArithmetic`, `TestParseFormatRoundTrip`, `TestAmountJSONIsString`, `FuzzParse` |
| `internal/x402` (D-03) | Encode/decode of the three headers against **golden files** in `internal/x402/testdata/` (`payment_required.golden`, `payment_signature.golden`, `payment_response.golden`); strict rejection of wrong version, scheme, network; `Match` mismatches | `TestCodecGolden` (`-update` flag regenerates goldens, reviewed in the diff), `TestDecodeRejects`, `TestMatch`, `FuzzDecodePaymentSignature` |
| `internal/evm` (D-16) | EIP-712 domain and `TransferWithAuthorization` hash against a vector from an independent implementation; signature recovers to the signer; authorization builder | `TestTypedDataHashVector`, `TestSignatureRecoversToSigner`, `TestBuildAuthorization` |
| `internal/signer` (D-21) | AES-GCM round trip, wrong master key fails, no key material in logs | `TestEncryptedSignerRoundTrip`, `TestWrongMasterKeyFails`, `TestSignerNeverLogsKey` |
| `internal/payment` state machine (D-13) | **Every legal and every illegal transition**: the test loops over all `State × Event` pairs; legal pairs must match the table in design-decisions.md, all others must return `ErrIllegalTransition` | `TestNextEveryPair`, `TestTerminalStatesAreFinal`, `TestUnknownExitsOnlyViaReconciler` |
| `internal/policy` (D-22) | Each rule alone with boundaries (`= limit` allowed, `limit + 1 unit` denied, empty allowlist, paused agent); evaluation order (first failure wins); reason codes | `TestRuleStatus`, `TestRuleAllowlist`, `TestRulePerTxMax`, `TestRuleDailyLimit`, `TestRuleApprovalThreshold`, `TestEvaluateOrder` |
| `internal/ledger` builders (D-09, D-10) | `Fund`, `Reserve`, `Settle`, `Release` produce postings that **sum to zero** and hit exactly the D-10 accounts | `TestBuildersSumToZero`, `TestBuilderAccounts` |
| `internal/outbox` (D-26) | HMAC-SHA256 against a fixed vector; tamper detection; backoff schedule for attempts 1–8 then `dead` | `TestWebhookSignatureVector`, `TestVerifyRejectsTampered`, `TestBackoffSchedule` |
| `internal/reconcile` (D-18) | Decision function over (used?, `validBefore`, now): settle / fail+release / wait | `TestReconcileBranches` |
| `internal/gateway` (D-05) | Order of calls with fake facilitator and fake upstream: no settle on upstream failure | `TestGatewaySettlesAfterUpstream`, `TestGatewayNoSettleOnUpstreamFailure`, `TestGateway402Golden` |
| `internal/payment` orchestrator (D-14) | With recording fakes for store, signer and seller: the state commit happens **before** each side effect | `TestCommitBeforeSideEffect`, `TestRetryReusesAuthorization` |
| `cmd/agentpay-mcp` (D-27) | JSON-RPC framing and tool calls against a golden stdin/stdout transcript | `TestMCPTranscriptGolden`, `TestMCPToolsCall` |

Fuzz seed corpora run as ordinary tests in `make test`; `make fuzz FUZZTIME=60s` fuzzes locally. Crashers are committed
under `testdata/fuzz/<Target>/`.

---

## 4. Integration and concurrency tests

### 4.1 Integration (real Postgres)

- Build tag `integration`. `make test-integration` runs `go test -tags integration ./...` against the compose Postgres
  (`make up`); CI uses a `postgres:16` service container.
- Each test gets a fresh schema: the harness creates `test_<random>` schema, runs the migration runner into it, and
  drops it afterwards, so tests can run in parallel and never see each other's rows.
- Covered: migrations (`TestMigrateFresh`, `TestMigrateIdempotent`, `TestMigrateRefusesEditedFile`), `WithTx`,
  append-only postings (`TestPostingsAreAppendOnly`), the deferred zero-sum trigger
  (`TestUnbalancedEntryFailsAtCommit`), budgets (`TestTopUpUpdatesCounterAndLedger`, `TestReserveInsufficientBudget`,
  `TestSettleAndReleaseMatchLedger`), transitions (`TestTransitionRejectsStaleState`, `TestPurchaseEventOrder`),
  idempotency (`TestIdempotentReplaySameResponse`, `TestIdempotencyKeyDifferentBody409`,
  `TestMissingIdempotencyKey400`), policy (`TestPolicyDeniedWritesNoLedger`), approvals (`TestApprovalFlow`), outbox
  (`TestOutboxSameTransaction`), the HTTP API (`TestCreateAgentShowsKeyOnce`, `TestStatsOverview`,
  `TestPaymentsCursorPagination`), and the end-to-end purchase with `mockfacilitator` and `demo-merchant` started
  in-process (`TestMinimalPurchaseMock`, `TestSettledPurchaseLedger`).
- Every integration test package ends with an audit check (`audit.MustBeClean(t, db)`), the same queries as §6.

### 4.2 Concurrency

| Test | Setup | Pass condition |
|---|---|---|
| `TestConcurrentReservationsNeverOverspend` (D-12) | One agent, limit $10.00. **1,000 goroutines** each call `Reserve($0.05)` at once (start barrier) | Exactly 200 succeed, 800 get `ErrInsufficientBudget`; `budgets.reserved = 10_000_000`; counter equals ledger balance; INV-1..INV-3 clean; green under `-race` |
| `TestIdempotencyConcurrentSameKey` (D-15) | 50 goroutines send the same `Idempotency-Key` and body | One payment row, one settle call at `mockfacilitator`, 50 identical responses |
| `TestTwoDispatchersNeverDoubleClaim` (D-25) | 2 dispatchers, 1,000 outbox rows | Every row delivered, none claimed twice (receiver counts by event ID) |
| `TestAgentsIsolated` | 3 agents purchasing in parallel | No posting touches another agent's accounts; each budget matches its own ledger |

Nightly runs the concurrency package with `-count=20` to shake out rare interleavings.

---

## 5. Fault injection

### 5.1 `mockfacilitator` scenarios

`cmd/mockfacilitator` (D-04) has no chain. It verifies signatures for real, records used nonces (rejecting reuse like
the USDC contract), and exposes the used-nonce set so the reconciler's fake `AuthorizationReader` can answer
`authorizationState`. A test sets the scenario with `POST /_scenario {"name": "...", "count": N}` (applies to the next
N calls); fault tests run serially (`-p 1`) because the scenario is global.

| Scenario | Behaviour | Expected AgentPay outcome | Test |
|---|---|---|---|
| `ok` | Normal verify and settle | `SETTLED`, one settle per nonce | every integration purchase |
| `verify_5xx` | `/verify` returns 500 | Gateway never forwards or settles; buyer `FAILED`, budget released | `TestFaultVerify5xx` |
| `settle_5xx` | `/settle` returns 500 without recording the nonce | Buyer `FAILED` (definite) or `UNKNOWN` per x402-protocol.md error mapping; audit clean | `TestFaultSettle5xx` |
| `settle_timeout` | `/settle` hangs past the client timeout, then records the nonce | Buyer `UNKNOWN`, budget stays reserved; reconciler → `SETTLED` | `TestFaultSettleTimeout`, `TestSubmitTimeoutBecomesUnknown` |
| `settle_lost_response` | Records the nonce as used (settled), then drops the connection before responding | Buyer `UNKNOWN`; reconciler sees nonce used → `SETTLED`; exactly one settlement | `TestFaultSettleLostResponse`, `TestSettleLostResponseReconcilesToSettled` |
| slow upstream (demo-merchant `?delay_ms=`) | Upstream slower than the gateway's upstream timeout | Gateway does not settle (D-05); buyer `FAILED` + release. If the buyer's own timeout fires first it is `UNKNOWN`, and the reconciler fails it once `validBefore` passes | `TestFaultSlowUpstreamNoSettle` |
| retry storm | 50 concurrent retries of one key, random client disconnects mid-request | One payment, settle count per nonce = 1 | `TestRetryStormNoDuplicateSettlement` |

Each fault test ends with `make audit`-equivalent checks and asserts the `mockfacilitator` settle count per nonce is
≤ 1.

### 5.2 Process-kill tests (failpoints)

A failpoint hook is compiled only with `-tags failpoint`, so release binaries contain none. When
`AGENTPAY_FAILPOINT=<name>` is set, `failpoint.Inject("<name>")` sends `SIGKILL` to its own process at that exact
point: no deferred cleanup, no graceful shutdown, like a real crash.

| Failpoint | Point in the flow | State left behind | After restart (expected) |
|---|---|---|---|
| `purchase.after_reserve_commit` | `RESERVED` committed, before signing | `RESERVED`, budget reserved | Startup sweep resolves it per D-13 (as fixed in WBS 2.3.1): terminal, budget released |
| `purchase.after_signed_commit` | Nonce and signature stored, before `SUBMITTED` | `SIGNED` | Never sent, so safe to fail and release (same sweep) |
| `purchase.after_submitted_commit` | `SUBMITTED` committed, before the HTTP call | `SUBMITTED` | Sweep → `UNKNOWN`; reconciler: nonce unused, `validBefore` passes → `FAILED` + release |
| `gateway.after_settle_before_response` | Seller settled, response not yet written | buyer `SUBMITTED` | Sweep → `UNKNOWN`; reconciler: nonce used → `SETTLED` |
| `purchase.after_response_before_commit` | Buyer got `PAYMENT-RESPONSE`, crash before committing `SETTLED` | `SUBMITTED` | Sweep → `UNKNOWN`; reconciler → `SETTLED` |
| `outbox.after_deliver_before_mark` | Webhook delivered, not marked delivered | outbox row pending | Redelivered with the same event ID (at-least-once, D-26) |

`TestKillAtEachCrashPoint` is a table over these rows. For each: start `agentpayd` (the `failpoint` build) with the
env var, send one purchase, wait for the process to exit, restart without the env var, advance past `validBefore`
(D-19) by configuring a short window, wait for the reconciler, then assert:

- the payment is terminal (`SETTLED` or `FAILED`), never stuck;
- `mockfacilitator` settle count for its nonce ≤ 1;
- `budgets.limit = available + reserved + spent` and the counters equal the ledger;
- `make audit` exits 0.

---

## 6. Invariant audit (`make audit`)

`agentpayd audit` runs these checks against the database and prints every violating row; `make audit` exits non-zero
on any row. It runs after every integration, fault, kill and load run, and on demand against the compose stack. Table
and column names follow [data-model.md](data-model.md); if that doc names these invariants differently, the M2
docs-sync leaf (WBS 2.8.1) makes them agree.

| ID | Invariant | Check (sketch) |
|---|---|---|
| INV-1 | **Balanced ledger.** Every journal entry's postings sum to zero (D-09) | `SELECT entry_id FROM postings GROUP BY entry_id HAVING SUM(amount) <> 0` |
| INV-2 | **Counters equal ledger.** For each agent, `budgets.reserved` = balance of `agent:{id}:reserved` and `budgets.spent` = balance of `agent:{id}:spent` (D-11) | join `budgets` with summed postings per account; any difference |
| INV-3 | **No overspend.** `reserved ≥ 0`, `spent ≥ 0`, `reserved + spent ≤ limit` for every agent (D-12) | `SELECT agent_id FROM budgets WHERE reserved < 0 OR spent < 0 OR reserved + spent > "limit"` |
| INV-4 | **No duplicate settlement.** At most one `SETTLED` payment per `(payer, nonce)` and per `(agent, idempotency key)`; non-null `tx_hash` values are unique (D-15, D-16) | `GROUP BY payer, nonce HAVING COUNT(*) FILTER (WHERE state='SETTLED') > 1`, same for keys and tx hashes |
| INV-5 | **Reservation matches state.** Payments in `RESERVED`, `SIGNED`, `SUBMITTED`, `UNKNOWN` hold exactly their amount in reserved; `SETTLED` has exactly one settle entry and no residual reservation; `DENIED`/`FAILED` have zero net reserved (D-10, D-17) | per-payment sum of postings on the agent's reserved/spent accounts vs state |
| INV-6 | **Legal history.** Each payment's `payment_events` sequence is a valid path through `Next()` from `CREATED`, and the last event matches `payments.state` (D-13) | done in Go: load events, replay through the pure `Next` table |

`TestAuditDetectsPlantedViolations` inserts one fixture per invariant (an unbalanced entry with the trigger disabled, a
drifted counter, an over-limit budget, two settled payments with one nonce, a stray reservation, an illegal event
sequence) and asserts each is reported.

---

## 7. Planted failures

Every safety check must have a test proving it can fail. The planted version is built with a `plant_*` build tag (or a
test-only hook) so it never ships. The rule is checked when the check is written and again at the v1.0 DoD walk.

| Safety check | Plant | Must fail |
|---|---|---|
| D-12 atomic reservation | `-tags plant_noguard`: drop `AND "limit" - spent - reserved >= $amt` from the reserve `UPDATE` | `TestConcurrentReservationsNeverOverspend` (overspend, INV-3) |
| D-09 zero-sum trigger | Disable the deferred trigger in the test schema and skip the Go check | `TestUnbalancedEntryFailsAtCommit`, INV-1 |
| D-11 same-transaction counters | `-tags plant_splittx`: update `budgets` in a separate transaction from the ledger, then fail the second | `TestSettleAndReleaseMatchLedger`, INV-2 |
| D-13 illegal transitions | Add a forbidden edge (e.g. `FAILED → SETTLED`) to the table | `TestNextEveryPair` |
| D-14 persist before acting | Swap the commit and the `Sign` call in the orchestrator | `TestCommitBeforeSideEffect`; `TestKillAtEachCrashPoint` row `after_signed_commit` |
| D-15 idempotency | Skip the key lookup | `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement` |
| D-16 nonce reuse on retry | Generate a fresh nonce on each retry | `TestRetryReusesAuthorization`; INV-4 in the retry storm |
| D-17 never release on a guess | Release the budget on timeout | `TestSubmitTimeoutBecomesUnknown`; `TestFaultSettleLostResponse` (released then settled ⇒ INV-5) |
| D-05 settle after upstream | Settle before forwarding | `TestGatewayNoSettleOnUpstreamFailure` |
| D-22 policy order | Swap two rules or drop per-tx max | `TestEvaluateOrder`, `TestRulePerTxMax` |
| D-26 HMAC | Sign without the timestamp | `TestWebhookSignatureVector` |
| `make audit` itself | Fixtures in `TestAuditDetectsPlantedViolations` | each INV reported |
| D-32 no `time.Now` in domain code | Throwaway `time.Now()` in `internal/policy` | `make lint` (forbidigo) |

---

## 8. Python agent tests (pytest)

- `agent/tests/`, Python 3.12, `pytest` and `ruff` (dev-only, recorded in D-29 per WBS 0.1.5).
- Unit tests use `httpx.MockTransport` (part of `httpx`, no extra mocking library): `test_client.py` (headers,
  `Idempotency-Key` generation and reuse on retry, problem+json → typed exceptions, money as strings),
  `test_purchase_waits_for_approval`, `test_webhook_consumer.py` (signature verify, dedupe on event ID).
- Integration tests are marked `@pytest.mark.integration` and run against `make up`:
  `test_research_agent_smoke` (buys market data, news and sentiment; total spend = $0.22 = `220000` units).
- PR job: `ruff check`, `ruff format --check`, `pytest -m "not integration"`; the integration marker runs in the job
  that has the compose stack.

## 9. Web tests

- `npm run lint` (ESLint with Next.js rules, plus `no-restricted-globals`/`no-restricted-syntax` forbidding
  `parseFloat` and `Number(` on money fields, wireframes design rule 4) and `npm run build` on every PR.
- A few component tests where bugs would be costly: `Money.test.tsx` (BigInt formatting of `"50000"` → `0.050000 USDC`
  / `$0.05`, large values, zero), `StatusChip.test.tsx` (every state maps to the fixed label and colour, text always
  present), `api.test.ts` (problem+json → error object), `Chart.test.tsx` (SVG renders sample data). The runner is
  the one recorded in D-29 (WBS 0.1.5).
- No end-to-end browser suite in v1; each screen is checked by hand against [wireframes.md](wireframes.md) with a
  screenshot (WBS 5.4.1).

## 10. Load test (k6)

The numbers here are **targets, not achieved benchmarks**. Results are recorded honestly in the M6 exit evidence,
pass or fail.

| Setting | Value |
|---|---|
| Stack | `make up` with `FACILITATOR=mock`, demo-merchant with zero delay, one `agentpayd` |
| Seed | `agentpayd seed --agents 1000` (1,000 agents, keys, budgets large enough for their share) |
| Profile | `test/k6/purchase.js`: 1,000 VUs, one agent key each, each VU loops `POST /v1/purchases` with a fresh `Idempotency-Key` over random services, plus 5 % deliberate retries with a reused key |
| Volume | 100,000 purchases total (`shared-iterations`) |
| Thresholds | `http_req_failed < 1%` (excluding expected `insufficient_budget`/`policy_denied`); gateway overhead p95 < 50 ms |
| Overhead metric | `agentpay_gateway_overhead_seconds` = gateway request time − upstream time − facilitator time, scraped from `/metrics` after the run (excludes upstream and chain by construction) |
| After the run | `make audit` must exit 0; INV-4 shows zero duplicate settlements; settled count in DB equals `mockfacilitator` settle count |
| Output | `make load` writes `test/k6/results/<date>-summary.json`, committed as evidence |

## 11. Testnet smoke test (manual)

- `make testnet-smoke` with `FACILITATOR=public` and a funded agent EOA (faucet runbook in `memory.md`): the research
  agent buys market data ($0.05).
- **Evidence = the tx hash.** Paste it into the milestone's exit evidence and CHANGELOG; sepolia.basescan.org must show
  a 50,000-unit USDC transfer from the agent's address to the service's `payTo`.
- Run in M1 (first real payment) and on the v1.0 release candidate. Never part of CI: it needs secrets, faucet funds
  and a third-party service (risks in the roadmap §4).
- The daily reconciliation report (D-18) run against Base Sepolia after a smoke test must show 0 mismatches.

## 12. Make targets and CI matrix

| Make target | Runs |
|---|---|
| `make fmt` / `fmt-check` | `gofmt`/`goimports` write / check |
| `make lint` | `golangci-lint run` (incl. the forbidigo `time.Now` rule) |
| `make test` | `go test ./...` (unit + fuzz seed corpora) |
| `make race` | `go test -race ./...` |
| `make test-integration` | `go test -tags integration ./...` against compose Postgres |
| `make faults` | `go test -tags integration,failpoint -p 1 ./test/faults/...` |
| `make audit` | `agentpayd audit` (INV-1..INV-6) |
| `make load` | seed + k6 profile (§10) |
| `make testnet-smoke` | §11 (manual) |
| `make all` | `fmt-check lint test build` |

| Check | `pr.yml` (every PR and push to `main`) | `nightly.yml` | Manual |
|---|---|---|---|
| Go fmt, vet, lint | yes | | |
| Go unit (`-race`) | yes | | |
| Integration (Postgres service) | yes | yes | |
| Concurrency | yes (`-count=1`) | yes (`-count=20`) | |
| Fault scenarios (§5.1) | short subset (`verify_5xx`, `settle_lost_response`) | all | |
| Process-kill suite (§5.2) | | yes | |
| `make audit` after suites | yes | yes | |
| Planted-failure checks (§7) | yes (each plant build expected to fail) | | |
| Python (ruff, pytest unit) | yes | integration marker | |
| Web (lint, build, component tests) | yes | | |
| k6 load (§10) | | weekly or on demand (M6) | yes |
| Testnet smoke (§11) | | | yes, evidence = tx hash |
| Terraform `validate`/`plan` (D-38, optional) | | | yes |

## 13. What "passing" means

A milestone's tests pass when the CI run is green **and** `make audit` is clean after it **and** every safety check
touched by the milestone still fails in its planted form. A flaky safety test is treated as a failing one until the
cause is found.
