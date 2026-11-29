# Implementation Roadmap

AgentPay is a **learning and portfolio project**: payment infrastructure that lets autonomous AI agents buy access to
paid APIs over x402 V2, inside budgets and spending policies, with a ledger that always balances. It runs on Base
Sepolia testnet only (D-06). **Simple beats clever**: one Go monolith (D-01), a Python agent, a Next.js dashboard,
Postgres and docker compose. AWS is optional (D-38).

This document splits the work into seven milestones (M0–M6). Each one has a goal, what you build, what you'll learn,
testable exit criteria, and a rough size in weeks. The task-level checklist is [WBS.md](../WBS.md) at the repo root.
Decisions are cited by ID from [design-decisions.md](design-decisions.md), which is binding: if this document and
design-decisions.md disagree, design-decisions.md wins and this document gets fixed.

Related: [architecture.md](architecture.md), [system-design.md](system-design.md), [api-design.md](api-design.md),
[data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md), [wireframes.md](wireframes.md),
[testing.md](testing.md).

> **Ground rules**
> 1. A milestone is done when every exit criterion passes and has a linked test name, CI run, `make` target output or
>    committed artifact (tx hash, k6 summary, screenshot). "It worked on my machine" is not evidence.
> 2. Safety tests are never removed. Each milestone adds to the unit, integration, fault and invariant suites
>    ([testing.md](testing.md)). A failing safety test stops feature work until it is fixed.
> 3. Scope is guarded by D-07. Anything on its "not in v1" list, or not needed for an exit criterion, goes to the
>    WBS `post-1.0` section.
> 4. Weeks are rough, for one person working steadily. Open decisions: D-41 (license) before M0 ends. D-19 and D-38
>    are `Proposed` and become `Decided` (or change) in M2 and M6.
> 5. Every milestone ends by re-reading the docs it touched against the code (the docs-sync leaf in each WBS section).
>    Docs written before the code drift from the plan; the code is what shipped.

---

## 1. Overview

| Milestone | Theme | Key decisions | Weeks |
|-----------|-------|---------------|-------|
| **M0** | Repo setup, tooling, skeleton, local stack | D-06, D-08, D-29, D-30, D-32, D-36, D-37, D-39, D-41 | 0.5 |
| **M1** | Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API | D-02–D-05, D-16, D-20, D-21, D-24, D-33, D-34 | 1 |
| **M2** | Financial core: ledger, payment state machine, idempotency, atomic budget reservation | D-09–D-17, D-19, D-31 | 1 |
| **M3** | Agentic platform: marketplace, policy engine, multi-agent, reconciliation | D-18, D-22, D-23, D-24 | 1 |
| **M4** | Events and tools: transactional outbox, webhooks, MCP server | D-25, D-26, D-27 | 0.5 |
| **M5** | Dashboard: Next.js operator console and stats API | D-28, D-33 | 1 |
| **M6** | Reliability and v1.0: failure injection, k6 load test, tracing, optional AWS | D-34, D-35, D-38 | 1 |
| | | **Total** | **6** |

### 1.1 Project test targets

These come from the project pitch. They are **targets the tests are designed to check, not benchmarks that have been
achieved**. Each one becomes a real number only when the linked test or run is green and its evidence is linked in the
milestone's "Exit evidence" table.

| Target | Checked by | Milestone |
|--------|-----------|-----------|
| 1,000 concurrent agents | k6 profile with 1,000 VUs, one agent key each (`make load`) | M6 |
| 100,000 simulated payments | Same k6 run, through `mockfacilitator`, `make audit` clean afterwards | M6 |
| Zero duplicate settlements during retry testing | `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement`, INV-4 | M2, M6 |
| Zero overspend under concurrency | `TestConcurrentReservationsNeverOverspend` (1,000 goroutines, D-12), INV-3 | M2 |
| Recovery from gateway crash and settlement timeouts | `TestKillAtEachCrashPoint`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse` | M2, M3, M6 |
| Gateway overhead p95 < 50 ms, excluding upstream and chain | `agentpay_gateway_overhead_seconds` histogram under the k6 run (mock facilitator, zero-delay upstream) | M6 |

---

## 2. Schedule

```mermaid
gantt
    title AgentPay v1.0 (learning project, rough weeks)
    dateFormat  YYYY-MM-DD
    axisFormat  %b %d

    section Build
    M0 Repo, tooling, local stack        :m0, 2026-12-01, 4d
    M1 Vertical slice + testnet payment  :m1, after m0, 7d
    M2 Ledger, state machine, budgets    :m2, after m1, 7d
    M3 Marketplace, policy, reconciler   :m3, after m2, 7d
    M4 Outbox, webhooks, MCP             :m4, after m3, 3d
    M5 Dashboard + stats API             :m5, after m4, 7d
    M6 Faults, k6, tracing, v1.0         :m6, after m5, 7d

    section Milestones
    v0.1 first testnet payment           :milestone, after m1, 0d
    v0.2 money is safe                   :milestone, after m2, 0d
    v1.0                                 :milestone, after m6, 0d
```

Half-week milestones are drawn as 4 and 3 calendar days.

```mermaid
flowchart LR
    M0[M0 Repo + stack] --> M1[M1 Vertical slice]
    M1 --> M2[M2 Financial core]
    M2 --> M3[M3 Policy, multi-agent, reconciler]
    M3 --> M4[M4 Outbox, webhooks, MCP]
    M2 --> M5[M5 Dashboard]
    M4 --> M5
    M5 --> M6[M6 Reliability, v1.0]
```

Why this order:
- **M1 before M2.** Touch the real protocol and the real chain first. EIP-712 domain mistakes and facilitator quirks
  are the biggest unknowns, and the financial core is easier to design once the slice works end to end.
- **M2 before M3.** The policy engine and the reconciler both act on payments in the state machine; the reconciler only
  makes sense once `UNKNOWN` exists (D-17, D-18).
- **M4 after M3.** Outbox events are emitted on state transitions, which must exist and be stable first (D-25).
- **M5 after M4.** The dashboard reads every admin API, including reconciliation and webhooks.
- **M6 last.** Failure injection and load tests exercise the whole system, and their results are the v1.0 evidence.

---

## 3. Milestones

Exit criteria that mention faults, failpoints or invariants use the harnesses in [testing.md](testing.md). Each exit
criterion names the test, `make` target or artifact that proves it.

### M0 — Repo setup, tooling, skeleton, local stack (0.5 week)

**Goal.** Clone, run `make up` and `make all`, and get lint, tests, migrations and CI passing locally and on GitHub.

**What you build.** Go module (D-39), license (D-41), the directory layout from design-decisions.md with stub binaries,
Makefile (`help all fmt fmt-check lint test test-integration race build up down migrate audit clean`), golangci-lint
with a `forbidigo` rule against `time.Now` in domain packages (D-30, D-32), `pr.yml` (D-37), docker compose with
Postgres 16 (D-36), `store.WithTx` (D-31), our own embedded migration runner (D-29), `clock`, `config` (testnet only,
D-06) and the `money` package (D-08). `CHANGELOG.md` and `memory.md`.

**What you'll learn.**
- How to lay out a Go monolith with packages per module and keep pure code separate from I/O.
- What a migration runner actually has to do (ordering, checksums, a lock) once you write one yourself.
- Why money is an integer and never a float.

**Exit criteria**
1. `make all` passes on a clean clone, and `pr.yml` (Go job with a Postgres service) is green on `main`.
2. `make up && make migrate` works on a clean machine; `TestMigrateFresh`, `TestMigrateIdempotent`,
   `TestMigrateRefusesEditedFile` are green.
3. `TestAmountArithmetic`, `TestParseFormatRoundTrip` and the `FuzzParse` seed corpus are green.
4. A throwaway PR adding `time.Now()` to `internal/policy` fails `make lint` (CI run linked, PR closed unmerged).
5. `agentpayd --version` prints version and git SHA; `TestConfigRejectsMainnet` is green.

**Exit evidence** (filled in at the exit review)

| # | Evidence |
|---|---|
| 1–5 | |

### M1 — Vertical slice (1 week)

**Goal.** One real paid request end to end: the Python research agent asks AgentPay to buy market data, the gateway
answers `402`, AgentPay signs an EIP-3009 USDC authorization, the facilitator verifies and settles it, and the agent
gets the data. First with `mockfacilitator`, then with the public facilitator on Base Sepolia.

**What you build.** The x402 V2 codec (D-03) with golden files. EIP-712 / EIP-3009 typed-data hashing and signing
(D-16), encrypted per-agent keys behind `Signer` (D-21). The `Facilitator` interface, HTTP client and
`cmd/mockfacilitator` (D-04). `cmd/demo-merchant` with five priced endpoints (D-24): market data $0.05, fundamentals
$0.10, news $0.02, sentiment $0.15, premium report $0.80. The gateway in D-05 order (D-02). Agents and API keys (D-20),
the HTTP API skeleton with problem+json (D-33), logs and metrics (D-34). A minimal purchase path with no ledger yet.
The Python `agentpay` client and a scripted research agent. A faucet runbook and `make testnet-smoke`.

**What you'll learn.**
- How x402 V2 works on the wire: who sends which header, and what the facilitator actually checks.
- How EIP-712 typed data and EIP-3009 `transferWithAuthorization` let a payer sign a transfer that someone else
  submits, and why the nonce makes it single-use.
- Why the seller settles only after the upstream succeeds (D-05).

**Exit criteria**
1. `TestCodecGolden`, `TestMatch` and the `FuzzDecodePaymentSignature` seed corpus are green.
2. `TestTypedDataHashVector` (vector from an independent implementation), `TestSignatureRecoversToSigner` and
   `TestSignerNeverLogsKey` are green.
3. `TestGateway402Golden`, `TestGatewaySettlesAfterUpstream` and `TestGatewayNoSettleOnUpstreamFailure` are green.
4. Local slice: `TestMinimalPurchaseMock` (integration) and `test_research_agent_smoke` (pytest against `make up`)
   are green.
5. **First real testnet payment:** `make testnet-smoke` with `FACILITATOR=public` buys market data; the **tx hash** is
   recorded here and sepolia.basescan.org shows a 50,000-unit USDC transfer to the service's `payTo`.
6. `pr.yml` is green with the Go and Python jobs.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–6 | |

### M2 — Financial core (1 week)

**Goal.** Money is safe. Every movement is a balanced double-entry, no agent can overspend under concurrency, a
retried request never pays twice, and a crash at any point leaves a payment in a state that can be resumed.

**What you build.** Append-only `journal_entries` + `postings` with pure posting builders and a deferred zero-sum
trigger (D-09, D-10). `budgets` counters updated in the same transaction as the ledger (D-11). Atomic reservation with
one conditional `UPDATE` (D-12). The payment state machine as a pure `Next` table (D-13), after closing its gaps (WBS
2.3.1). The buyer orchestrator with persist-before-acting (D-14) and a stored nonce and signature reused on every retry
(D-16). The idempotency key store (D-15). `UNKNOWN` handling (D-17) and a startup recovery sweep. `mockfacilitator`
fault scenarios. A failpoint hook (build tag `failpoint`). `make audit` with INV-1..INV-6.

**What you'll learn.**
- How one conditional `UPDATE` beats locks for a budget race, and how to prove it with 1,000 goroutines.
- Why "persist before acting" turns a crash into a known state instead of a guess.
- The difference between idempotency at the API (`Idempotency-Key`) and at the chain (the EIP-3009 nonce).

**Exit criteria**
1. `TestConcurrentReservationsNeverOverspend` (1,000 goroutines) is green under `-race`, **and fails** when run with
   `-tags plant_noguard` (the `WHERE` guard removed).
2. `TestNextEveryPair`, `TestTerminalStatesAreFinal` and `TestUnknownExitsOnlyViaReconciler` are green.
3. `TestBuildersSumToZero`, `TestUnbalancedEntryFailsAtCommit` and `TestPostingsAreAppendOnly` are green.
4. `TestCommitBeforeSideEffect` and `TestRetryReusesAuthorization` are green.
5. `TestIdempotentReplaySameResponse`, `TestIdempotencyKeyDifferentBody409` and `TestIdempotencyConcurrentSameKey`
   (50 goroutines, one payment, one settlement) are green.
6. `TestSubmitTimeoutBecomesUnknown`, `TestUnknownBlocksNewPaymentForKey` and `TestStartupRecoverySweep` are green.
7. `make audit` exits 0 after the full integration suite, and `TestAuditDetectsPlantedViolations` is green.
8. D-19 is `Decided` (or changed) in design-decisions.md.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–8 | |

### M3 — Agentic platform (1 week)

**Goal.** Several agents, each with its own wallet, budget and policy, discover services in a marketplace and buy them;
risky payments wait for a human; payments with an unknown outcome are resolved against the chain.

**What you build.** Marketplace API and catalog-driven gateway routes (D-24). The policy engine: pure rules, ordered
evaluation, reason codes, a dry-run endpoint (D-22). Human approval (D-23). Agent management endpoints and a
multi-agent research run. The reconciler goroutine using USDC `authorizationState` (D-18), tx hash lookup, and the
daily settled-vs-on-chain report.

**What you'll learn.**
- How to keep business rules as data plus pure functions, so they are easy to test and explain.
- How to resolve an uncertain outcome from an external source of truth instead of guessing (never release on a
  guess, D-17).

**Exit criteria**
1. Every policy rule has a table test with boundaries; `TestEvaluateOrder` is green and fails with the planted rule
   swap (WBS 3.2.6).
2. `TestPolicyDeniedWritesNoLedger`, `TestEvaluateDryRunHasNoSideEffects` and `TestApprovalFlow` are green.
3. `TestAgentsIsolated` (3 agents in parallel) and `TestNewServiceRoutableWithoutRestart` are green.
4. `TestReconcileBranches` (all three D-18 branches, fake clock) and `TestSettleLostResponseReconcilesToSettled` are
   green.
5. One daily report run against Base Sepolia covering the testnet payments so far shows 0 mismatches (report output
   committed as an artifact).

**Exit evidence**

| # | Evidence |
|---|---|
| 1–5 | |

### M4 — Events and tools (0.5 week)

**Goal.** Other systems hear about payments reliably, and an LLM agent can pay through MCP tools.

**What you build.** Transactional outbox and a `SKIP LOCKED` dispatcher (D-25). Webhooks with HMAC-SHA256 signatures,
exponential backoff, dead-lettering and manual replay (D-26). A Python example consumer. `cmd/agentpay-mcp`, our own
stdio JSON-RPC MCP server with `list_services`, `get_budget` and `purchase` (D-27).

**What you'll learn.**
- Why "write the event in the same transaction" removes the dual-write problem.
- What at-least-once delivery means for consumers (dedupe on event ID).
- How small the MCP protocol really is underneath.

**Exit criteria**
1. `TestOutboxSameTransaction` and `TestTwoDispatchersNeverDoubleClaim` are green.
2. `TestWebhookSignatureVector`, `TestDeliveryGoesDeadAfter8`, `TestReplayKeepsEventID` and
   `test_webhook_consumer.py` are green.
3. `TestMCPTranscriptGolden` and `TestMCPToolsCall` are green, and a transcript of one paid call from a real MCP
   client is committed.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–3 | |

### M5 — Dashboard (1 week)

**Goal.** An operator can see and run everything from a browser: agents, budgets, policies, the marketplace, payments
with their ledger, reconciliation, webhooks, and an agent simulator for demos.

**What you build.** Stats and admin list APIs. A Next.js App Router + TypeScript app in `web/` with our own components
and CSS modules, hand-written SVG charts and no UI kit (D-28). Every screen in [wireframes.md](wireframes.md):
Overview, Agents, Agent detail, Marketplace, Transactions + Payment detail, Reconciliation, Webhooks, Agent simulator.
The simulator-run backend.

**What you'll learn.**
- How to show money exactly in a browser (BigInt, unit strings) without ever using floats.
- How to build a small, consistent component set instead of reaching for a UI kit.

**Exit criteria**
1. The web job in `pr.yml` (lint, build, `Money.test.tsx`, `StatusChip.test.tsx`, `api.test.ts`) is green; ESLint
   forbids `parseFloat` in `web/`.
2. All eight wireframe screens are implemented; a screenshot per screen is linked in WBS 5.4.1 and wireframes.md
   matches what was built.
3. `TestStatsOverview`, `TestPaymentsCursorPagination` and `TestSimulatorRunCreatesPayments` are green.
4. `web/package.json` has no UI-kit or chart-library dependency (checked in the exit review).

**Exit evidence**

| # | Evidence |
|---|---|
| 1–4 | |

### M6 — Reliability and v1.0 (1 week)

**Goal.** Show, with evidence, that AgentPay keeps its promises under faults, crashes and load, then ship v1.0.

**What you build.** The fault suite and the process-kill suite with failpoints, a retry storm test, `nightly.yml`. A
1,000-agent seed command and a k6 profile for 100,000 payments. The gateway-overhead histogram. OpenTelemetry tracing
with Grafana, Tempo and Prometheus in compose (D-34). Optional Terraform for ECS Fargate + RDS + Secrets Manager
(D-38). README with a demo, article outlines, a final docs pass, and the v1.0 tag.

**What you'll learn.**
- How to design a failure test that would actually catch the bug (and prove it can fail).
- How to read a load test honestly: what was measured, what was excluded, what the numbers do not say.

**Exit criteria**
1. `TestFaultVerify5xx`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse` and `TestFaultSlowUpstreamNoSettle`
   are green in `nightly.yml`, each followed by a clean `make audit`.
2. `TestKillAtEachCrashPoint` is green for every failpoint in testing.md §5.2.
3. `TestRetryStormNoDuplicateSettlement` is green (target: zero duplicate settlements).
4. `make load`: 1,000 VUs, 100,000 payments through `mockfacilitator`, k6 summary committed, `make audit` clean
   afterwards; gateway overhead p95 reported against the < 50 ms target (pass or fail recorded honestly).
5. `TestPurchaseSpans` is green and a Grafana screenshot of one purchase trace is linked.
6. README quick start works on a clean clone; `make testnet-smoke` on the release candidate gives a new tx hash.
7. `pr.yml` and `nightly.yml` are green on the release commit; D-38 is `Decided` (built, or deferred to post-1.0).

**Exit evidence**

| # | Evidence |
|---|---|
| 1–7 | |

---

## 4. Risks

| Risk | What to do about it |
|------|---------------------|
| Public facilitator is down, rate-limited, or doesn't support `exact` on `eip155:84532` | Everything except the testnet smoke runs on `mockfacilitator` (D-04), so work never blocks. If the public one stays unusable, run a self-hosted facilitator (open-source reference implementation) against Base Sepolia behind the same `Facilitator` interface, and record the change in D-04. |
| Faucet limits (little USDC per day) | Payments are cents; one faucet drip covers hundreds of smoke runs. Fund a few EOAs early in M1, never run load tests on testnet, and keep testnet runs to the smoke test and the daily report. |
| EIP-712 domain mismatch (wrong `name`/`version`/`chainId`/contract) makes every signature invalid | Read `name` and `version` from the contract, test against an independent vector (`TestTypedDataHashVector`), and verify signatures locally in `mockfacilitator` before touching the chain. Add any failing real-world case as a regression vector. |
| Scope creep (nice ideas eat the six weeks) | D-07 is the guard. New ideas go to WBS `post-1.0` with a reason. AWS (D-38), LLM mode and extra screens are optional. If a milestone overruns by more than half its size, cut optional leaves before starting the next milestone. |
| Leaf count is high for six weeks (139 leaves) | Most leaves are a few hours. Do the safety leaves (M2, M6 faults) fully; trim polish leaves (demo GIF, article outlines, Terraform) first. |
| Concurrency or crash bugs that tests miss | Every safety check has a planted failure (testing.md §7). `make audit` runs after every integration, fault and load run. Never re-run a red safety test until it is green; investigate first. |
| Reconciler can't decide because the RPC endpoint is flaky | `UNKNOWN` keeps the budget reserved (D-17); waiting is always safe. Retry RPC with backoff; the short `validBefore` window (D-19) bounds how long a payment stays unknown. |
| Losing context between work sessions | Keep `memory.md` and `CHANGELOG.md` up to date at every milestone exit; tick WBS leaves in the PR that does the work. |

---

## 5. Definition of Done for v1.0

`v1.0.0` is tagged when all of these hold, each with a link to a CI run, test, `make` output or artifact:

- [ ] M0–M6 exit criteria all met, and WBS.md fully ticked (or leftover items moved to `post-1.0` with a reason).
- [ ] No `Open` decisions remain in design-decisions.md (D-41 decided); D-19 and D-38 are `Decided`.
- [ ] Zero overspend: `TestConcurrentReservationsNeverOverspend` green on the release commit, and its planted failure
      still fails.
- [ ] Zero duplicate settlements: `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement` green;
      INV-4 clean after the k6 run.
- [ ] Crash and timeout recovery: `TestKillAtEachCrashPoint` and the four `TestFault*` tests green in `nightly.yml`.
- [ ] Ledger always balances: `make audit` (INV-1..INV-6) exits 0 after the integration suite, the fault suite and the
      100,000-payment k6 run.
- [ ] Load targets checked (targets, not promises): k6 summary for 1,000 VUs / 100,000 payments committed; gateway
      overhead p95 recorded against the < 50 ms target, excluding upstream and chain.
- [ ] At least two real Base Sepolia payments with tx hashes (M1 and the release candidate), and one daily report with
      0 mismatches.
- [ ] Dashboard: all eight wireframe screens work against `make up`.
- [ ] MCP: one paid call from a real MCP client, transcript committed.
- [ ] `pr.yml` and `nightly.yml` green on the release commit.
- [ ] Docs match what was built (final docs pass, WBS 6.5.4). README quick start works on a clean clone. Known
      limitations listed: testnet only, custodial encrypted keys, single admin token, everything in D-07.
- [ ] `CHANGELOG.md` has a `1.0.0` section. `memory.md` has a lessons-learned section.
