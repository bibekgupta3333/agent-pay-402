# Implementation Roadmap

AgentPay is a **learning and portfolio project**: payment infrastructure that lets autonomous AI agents buy access to
paid APIs over x402 V2, inside budgets and spending policies, with a ledger that always balances. It runs on Base
Sepolia testnet only (D-06). **Simple beats clever**: one Go monolith (D-01) run as `api`, `gateway` and `worker`
modes, a Python agent, a Next.js dashboard, Postgres, Redis as a cache and rate limiter (D-42), NATS JetStream for
events (D-43), two Helm charts (D-44) installed on kind and, through Argo CD (D-50), on a minimal single-node EKS cluster
in a real AWS account (D-46). Infrastructure is real but sized to the minimum that works, and EKS exists only while a
demo runs. The project ends with a built-in, scripted demo (D-51): four scenarios that each prove one money invariant,
run from the dashboard or `make demo`, locally, in CI and on EKS.

This document splits the work into eight milestones (M0–M7). Each one has a goal, what you build, what you'll learn,
testable exit criteria, and a rough size in weeks. The task-level checklist is [WBS.md](../WBS.md) at the repo root.
Decisions are cited by ID from [design-decisions.md](design-decisions.md), which is binding: if this document and
design-decisions.md disagree, design-decisions.md wins and this document gets fixed.

Related: [architecture.md](architecture.md), [system-design.md](system-design.md), [api-design.md](api-design.md),
[data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md), [wireframes.md](wireframes.md),
[testing.md](testing.md), [deployment.md](deployment.md).

> **Ground rules**
> 1. A milestone is done when every exit criterion passes and has a linked test name, CI run, `make` target output or
>    committed artifact (tx hash, `make demo` output, screenshot, `helm list` output). "It worked on my machine" is not evidence.
> 2. Safety tests are never removed. Each milestone adds to the unit, integration, fault and invariant suites
>    ([testing.md](testing.md)). A failing safety test stops feature work until it is fixed.
> 3. Scope is guarded by D-07. Anything on its "not in v1" list, or not needed for an exit criterion, goes to the
>    WBS `post-1.0` section.
> 4. Weeks are rough, for one person working steadily. Open decisions: D-41 (license) before M0 ends. D-19 is
>    `Proposed` and becomes `Decided` (or changes) in M2. D-38 (ECS) is superseded by D-46 (EKS).
> 5. Every milestone ends by re-reading the docs it touched against the code (the docs-sync leaf in each WBS section).
>    Docs written before the code drift from the plan; the code is what shipped.
> 6. **Cloud costs money only while it exists.** EKS is created for a session and destroyed with `make eks-down` the
>    same day (D-46), with an AWS Budgets alarm as the backstop. Everything else, including the Argo CD rehearsal,
>    runs on compose or kind for free.

---

## 1. Overview

| Milestone | Theme | Key decisions | Weeks |
|-----------|-------|---------------|-------|
| **M0** | Repo setup, tooling, skeleton, local stack (Postgres, Redis, NATS), `agentpayd` modes | D-01, D-06, D-08, D-29, D-30, D-32, D-36, D-37, D-39, D-41 | 0.5 |
| **M1** | Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API | D-02–D-05, D-16, D-20, D-21, D-24, D-33, D-34 | 1 |
| **M2** | Financial core: ledger, payment state machine, idempotency, atomic budget reservation | D-09–D-17, D-19, D-31 | 1 |
| **M3** | Guardrails: two-rule policy (per-purchase max, daily limit), Redis rate limit and catalog cache, reconciliation, fault and crash suite | D-18, D-22, D-35, D-42 | 0.5 |
| **M4** | Events: transactional outbox → NATS JetStream → `reconcile-trigger` and `stats` consumers | D-25, D-43, D-49 | 0.5 |
| **M5** | Dashboard and demo: Overview, Agents, Transactions + Payment detail, stats API, demo runner, Demo screen, `make demo` | D-28, D-33, D-42, D-51 | 1 |
| **M6** | Kubernetes on AWS: two Helm charts, OCI chart store, kind rehearsal, minimal EKS via Terraform, Argo CD GitOps | D-37, D-44, D-45, D-46, D-47, D-48, D-49, D-50 | 1.5 |
| **M7** | Demo day and v1.0: four scenarios on EKS, failures shown live, real testnet payment, README walkthrough | D-46, D-50, D-51 | 0.5 |
| | | **Total** | **6.5** |

### 1.1 Project test targets

These come from the project pitch. They are **targets the tests are designed to check, not benchmarks that have been
achieved**. Each one becomes a real number only when the linked test or run is green and its evidence is linked in the
milestone's "Exit evidence" table.

| Target | Checked by | Milestone |
|--------|-----------|-----------|
| Zero overspend under concurrency | `TestConcurrentReservationsNeverOverspend` (1,000 goroutines, D-12), `concurrent-burst` demo scenario, INV-3 | M2, M5 |
| Zero duplicate settlements during retry testing | `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement`, `duplicate-retry` demo scenario, INV-4 | M2, M3, M5 |
| Recovery from gateway crash and settlement timeouts | `TestKillAtEachCrashPoint`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse`, `settlement-timeout` demo scenario | M2, M3, M5 |
| Purchases unaffected by Redis or NATS outages | `TestPurchaseSucceedsWhenRedisDown`, `TestOutboxDrainsAfterNatsOutage`, the live failures on demo day | M3, M4, M7 |
| The four demo scenarios pass on every stack | `make demo` exits 0 on compose (every PR), kind and EKS (via Argo CD) | M5, M7 |

The k6 targets (1,000 concurrent agents, 100,000 payments, gateway overhead p95) were dropped with k6 on 2026-11-29
(D-07); they are post-1.0.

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
    M3 Policy, rate limit, reconciler    :m3, after m2, 3d
    M4 Outbox, NATS consumers            :m4, after m3, 3d
    M5 Dashboard + demo                  :m5, after m4, 7d
    M6 Helm, OCI, kind, EKS, Argo CD     :m6, after m5, 11d
    M7 Demo day, v1.0                    :m7, after m6, 3d

    section Milestones
    v0.1 first testnet payment           :milestone, after m1, 0d
    v0.2 money is safe                   :milestone, after m2, 0d
    v0.5 make demo passes                :milestone, after m5, 0d
    v0.6 first GitOps release on EKS     :milestone, after m6, 0d
    v1.0                                 :milestone, after m7, 0d
```

Half-week milestones are drawn as 4 (M0) and 3 (M3, M4, M7) calendar days; M6's 1.5 weeks as 11. Total 6.5 weeks.

```mermaid
flowchart LR
    M0[M0 Repo + stack] --> M1[M1 Vertical slice]
    M1 --> M2[M2 Financial core]
    M2 --> M3[M3 Policy, rate limit, reconciler]
    M3 --> M4[M4 Outbox, NATS consumers]
    M2 --> M5[M5 Dashboard and demo]
    M4 --> M5
    M5 --> M6[M6 Kubernetes on AWS: Helm, kind, EKS, Argo CD]
    M6 --> M7[M7 Demo day, v1.0]
```

Why this order:
- **M1 before M2.** Touch the real protocol and the real chain first. EIP-712 domain mistakes and facilitator quirks
  are the biggest unknowns, and the financial core is easier to design once the slice works end to end.
- **M2 before M3.** The policy engine and the reconciler both act on payments in the state machine; the reconciler only
  makes sense once `UNKNOWN` exists (D-17, D-18).
- **M4 after M3.** Outbox events are emitted on state transitions, which must exist and be stable first (D-25).
- **M5 after M4.** The dashboard and the Demo screen's live feed read the stats the `stats` consumer keeps, and the
  `settlement-timeout` scenario needs the reconciler (M3) and `reconcile-trigger` (M4).
- **Redis in M3, NATS in M4.** Each arrives with the first feature that needs it (rate limiting next to the policy
  engine; JetStream next to the outbox). Compose runs both from M0 so CI and the local stack never change shape.
- **M6 after M5.** The chart packages every component, including the dashboard, so it is written once against a
  complete system rather than chased through each milestone. Inside M6, the GitOps layout is rehearsed on kind before
  any AWS resource exists, so the paid cluster is only up for the real deploy and its tests.
- **Fault suite in M3.** The crash and fault tests only reach a terminal state once the reconciler exists, so they
  land with it rather than waiting for the end.
- **M7 last.** Demo day runs the finished system on EKS: the four scenarios, the live failures, then the v1.0 tag and
  teardown.

---

## 3. Milestones

Exit criteria that mention faults, failpoints or invariants use the harnesses in [testing.md](testing.md). Each exit
criterion names the test, `make` target or artifact that proves it.

### M0 — Repo setup, tooling, skeleton, local stack (0.5 week)

**Goal.** Clone, run `make up` and `make all`, and get lint, tests, migrations and CI passing locally and on GitHub,
with the full local dependency set (Postgres, Redis, NATS) running from day one.

**What you build.** Go module (D-39), license (D-41), the directory layout from design-decisions.md with stub binaries,
the `agentpayd` mode skeleton `api|gateway|worker|all|migrate` (D-01), Makefile (`help all fmt fmt-check vet lint
test test-integration race build up down migrate audit clean`), golangci-lint with a `forbidigo` rule against `time.Now` in
domain packages (D-30, D-32), `pr.yml` with Postgres and Redis service containers and NATS
started by `docker run` (service containers can't take `-js`) (D-37), docker compose with
Postgres 16, Redis 7 (no persistence) and NATS with JetStream (D-36), `store.WithTx` (D-31), our own embedded migration
runner (D-29), `clock`, `config` (testnet only, D-06) and the `money` package (D-08). `CHANGELOG.md` and `memory.md`.

**What you'll learn.**
- How to lay out a Go monolith with packages per module and keep pure code separate from I/O.
- What a migration runner actually has to do (ordering, checksums, a lock) once you write one yourself.
- Why money is an integer and never a float.
- How one binary with several modes keeps a monolith deployable as separate processes (D-01).

**Exit criteria**
1. `make all` passes on a clean clone, and `pr.yml` (Go job with Postgres, Redis and NATS services) is green on `main`.
2. `make up` reports Postgres, Redis and NATS healthy; `make migrate` works on a clean machine; `TestMigrateFresh`,
   `TestMigrateIdempotent`, `TestMigrateRefusesEditedFile` are green.
3. `TestAmountArithmetic`, `TestParseFormatRoundTrip` and the `FuzzParse` seed corpus are green.
4. A throwaway PR adding `time.Now()` to `internal/policy` fails `make lint` (CI run linked, PR closed unmerged).
5. `agentpayd --version` prints version and git SHA; `TestConfigRejectsMainnet` and `TestModeDispatch` are green.

**Exit evidence** (exit review 2026-11-29, tag `v0.0.1`)

| # | Evidence |
|---|---|
| 1 | Clean clone of `main` at `cb00e3c`: `make all` exit 0. `pr.yml` green on `main` (run 46310774438). Later `main` commits before the tag are docs-only. |
| 2 | Same clone: `make up` → postgres, redis, nats healthy; `make migrate` applied 1 then 0; `make test-integration` exit 0. The same migration tests (`TestMigrateFresh`, `TestMigrateIdempotent`, `TestMigrateRefusesEditedFile`) run in CI's integration step of run 46310774438. |
| 3 | `TestAmountArithmetic`, `TestParseFormatRoundTrip`, `FuzzParse` seed corpus PASS (plus `FuzzUnmarshalJSON`, math/big oracle). |
| 4 | Throwaway PR #8 planted `time.Now()` in `internal/policy/planted.go`; CI lint failed with forbidigo (run 46310810530); closed unmerged. |
| 5 | `bin/agentpayd --version` → `agentpayd cb00e3c (cb00e3c)`; `TestConfigRejectsMainnet`, `TestModeDispatch` PASS. |

PRs: #1 skeleton, #3 tooling/CI, #2 money, #4 store/config, #5 run modes, #7 CI ports + DB connect bound, #9 docs sync.
Every PR had an independent review before merge; reviews found real bugs in #2, #3, #4 and #5 (see memory.md).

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
3. `TestGateway402Golden`, `TestHandlerVerifiesForwardsAndSettlesSuccessfulUpstream` and
   `TestHandlerRetainsNonceAfterUpstreamFailureWithoutSettlement` are green.
4. Local slice: `TestMinimalPurchaseMock` (integration) and `test_research_agent_smoke` (pytest against `make up`)
   are green.
5. **First real testnet payment:** `make testnet-smoke` with `FACILITATOR=public` buys market data; the **tx hash** is
   recorded here and sepolia.basescan.org shows a 50,000-unit USDC transfer to the service's `payTo`.
6. `pr.yml` is green with the Go and Python jobs.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–3 | Codec, signer, and gateway tests passed in [sandbox purchase CI](https://github.com/bibekgupta3333/agent-pay-402/actions/runs/46332943302). |
| 4 | `TestMinimalPurchaseMock` and `test_research_agent_smoke` passed on local Compose. `make agent-demo` settled three mock purchases for $0.22. |
| 5 | Pending. The [testnet runbook](testnet-setup.md) and `make testnet-smoke` are available. Funding and settlement still need on-chain evidence. |
| 6 | [Backend and Python CI passed](https://github.com/bibekgupta3333/agent-pay-402/actions/runs/46332943302). |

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

### M3 — Guardrails (0.5 week)

**Goal.** Every agent buys within a simple policy, a noisy agent is rate-limited without Redis ever becoming part of
money correctness, and payments with an unknown outcome are resolved against the chain. The crash and fault suite
proves that every crash point ends in a terminal state.

**What you build.** The policy engine (D-22): two rules as data, per-purchase max and daily limit, plus the agent's
`active/paused` status, evaluated by pure functions with reason codes; pause/resume and top-up endpoints. The
reconciler in the worker using USDC `authorizationState` (D-18), tx hash lookup, and the daily settled-vs-on-chain
report. Redis (D-42): a per-agent token bucket in one Lua script returning `429 rate_limited`, failing **open** when
Redis is down, and a 60 s catalog cache, both behind `ratelimit.Limiter` / `cache.Cache` interfaces. The fault suite
(mockfacilitator scenarios, slow upstream, retry storm) and the process-kill suite over the failpoints, both in
`nightly.yml`.

**What you'll learn.**
- How to keep business rules as data plus pure functions, so they are easy to test and explain.
- How to resolve an uncertain outcome from an external source of truth instead of guessing (never release on a
  guess, D-17).
- Why a Lua script makes a Redis token bucket atomic, and why a cache may fail open while a budget may not (D-12, D-42).

**Exit criteria**
1. `TestRuleStatus`, `TestRulePerPurchaseMax` and `TestRuleDailyLimit` (with boundaries) are green; `TestEvaluateOrder`
   is green and fails with the planted rule swap (WBS 3.1.6).
2. `TestPolicyDeniedWritesNoLedger`, `TestPausedAgentDenied` and `TestAgentsIsolated` (3 agents in parallel) are green.
3. `TestReconcileBranches` (all three D-18 branches, fake clock) and `TestSettleLostResponseReconcilesToSettled` are
   green.
4. One daily report run against Base Sepolia covering the testnet payments so far shows 0 mismatches (report output
   committed as an artifact).
5. `TestTokenBucketLua`, `TestRateLimited429NoPaymentRow`, `TestCatalogFallsThroughWhenRedisDown` and
   `TestPurchaseSucceedsWhenRedisDown` (Redis container stopped; purchases settle, fail-open metric increments) are
   green.
6. `TestFaultVerify5xx`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse`, `TestFaultSlowUpstreamNoSettle`,
   `TestRetryStormNoDuplicateSettlement` and `TestKillAtEachCrashPoint` (every failpoint in testing.md §5.2) are green
   in `nightly.yml`, each followed by a clean `make audit`.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–6 | |

### M4 — Events (0.5 week)

**Goal.** Payment events reach NATS JetStream reliably, the payment path never waits on the broker, and two consumers
act on them exactly once in effect.

**What you build.** Transactional outbox and a `SKIP LOCKED` relay in the worker that publishes to JetStream with
`Nats-Msg-Id = event_id` (D-25). Stream `AGENTPAY_EVENTS` set up idempotently on worker start, and two durable
consumers, each idempotent on `event_id` through `processed_events` (D-43): `reconcile-trigger` (`payment.unknown` →
immediate reconcile attempt; polling stays the backstop) and `stats` (refreshes dashboard aggregates and the Demo
screen's live feed, in `internal/cache`, D-49).

**What you'll learn.**
- Why "write the event in the same transaction" removes the dual-write problem, and why the outbox stays even with a
  broker (a publish can't commit atomically with Postgres).
- What at-least-once delivery means end to end: broker dedupe window on publish, `event_id` dedupe in every consumer.

**Exit criteria**
1. `TestOutboxSameTransaction` and `TestTwoRelaysNeverDoubleClaim` are green.
2. `TestEnsureStreamIdempotent`, `TestRelayCrashAfterPublishNoDuplicateDelivery` and
   `TestConsumerRedeliveryIsIdempotent` are green.
3. `TestConsumersSurviveRestart` and `TestUnknownEventTriggersReconcile` are green.
4. `TestOutboxDrainsAfterNatsOutage` is green: with NATS stopped, purchases still settle and the outbox backs up; after
   restart it drains, and each event is in the stream once and handled once per consumer.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–4 | |

### M5 — Dashboard and demo (1 week)

**Goal.** An operator can watch agents, budgets and payments from a browser, and anyone can run a demo that proves
the money invariants live: four scripted scenarios against the real purchase path, each with pass/fail checks, from the
Demo screen or `make demo`.

**What you build.** Stats and admin list APIs (stats cached 30 s in Redis, refreshed by the `stats` consumer, D-42,
D-43). A Next.js App Router + TypeScript app in `apps/web/` with our own components and CSS modules, hand-written SVG
charts and no UI kit (D-28), and the operator screens from [wireframes.md](wireframes.md): Overview, Agents (budget
top-up and pause), Transactions + Payment detail. The demo runner `internal/demo` (D-51), constructed only when
`DEMO_MODE=true`, with the four scenarios `research-agent`, `duplicate-retry`, `concurrent-burst` and
`settlement-timeout`, each a pure script of steps plus expected outcomes; the endpoints `POST /v1/admin/demo/reset`
and `POST /v1/admin/demo/scenarios/{name}`; the Demo screen (live payment feed, budget bar, per-check pass/fail);
`make demo`, which exits non-zero on any failed check, and a demo smoke job in `pr.yml`.

**What you'll learn.**
- How to show money exactly in a browser (BigInt, unit strings) without ever using floats.
- How to build a small, consistent component set instead of reaching for a UI kit.
- How to turn invariants into a demo that can fail: a scenario is only convincing if a wrong expectation goes red.

**Exit criteria**
1. The web job in `pr.yml` (lint, build, `Money.test.tsx`, `StatusChip.test.tsx`, `api.test.ts`) is green; ESLint
   forbids `parseFloat` in `apps/web/`.
2. The four screens (Overview, Agents, Transactions + Payment detail, Demo) are implemented; a screenshot per screen
   is linked in WBS 5.6.1 and wireframes.md matches what was built.
3. `TestStatsOverview` and `TestPaymentsCursorPagination` are green.
4. `TestDemoModeOffByDefault`, `TestDemoResearchAgent`, `TestDemoDuplicateRetry`, `TestDemoConcurrentBurst` and
   `TestDemoSettlementTimeout` are green.
5. **`make demo` passes all four checks** against `make up` (exit 0, `make audit` clean afterwards), exits non-zero
   with a planted wrong expectation, and the `pr.yml` demo smoke job is green.
6. `apps/web/package.json` has no UI-kit or chart-library dependency (checked in the exit review).

**Exit evidence**

| # | Evidence |
|---|---|
| 1–6 | |

### M6 — Kubernetes on AWS (1.5 weeks)

**Goal.** The same system that runs in compose is released the GitOps way: CI publishes two versioned charts to an OCI
registry and opens a version-bump PR, and merging that PR is the deploy. The layout is rehearsed on kind with Argo CD
first, then a minimal EKS cluster in a real AWS account (built by Terraform, with a Budgets alarm) syncs it, makes one
real testnet payment, survives a drift and a rollback, and is torn down again with the cost recorded.

**What you build.** Two Helm charts (D-44): `infra/helm/agentpay-platform` (our own Postgres StatefulSet and Redis
templates, the official `nats` chart as its only dependency, and the `pg_dump` CronJob, D-47) and `infra/helm/agentpay`
(our own templates for `api`, `gateway`, `worker`, `web`, `demo-merchant`, optional `mockfacilitator`). The migrate Job
is a plain `pre-install,pre-upgrade` hook, which Argo CD runs as **PreSync** (D-44). Per chart: `values.yaml`,
`values-kind.yaml`, `values-eks.yaml` and `values.schema.json`; a `helm test` pod and a PostSync smoke Job. Every pod has
requests/limits, probes and runs as non-root. Multi-arch (amd64 + arm64) images; a tag-triggered `release.yml` that
pushes images and both charts to GHCR (D-45) and opens the bump PR in `infra/gitops/` (D-37). `infra/gitops/{kind,eks}/`:
a root Application (app-of-apps) with `agentpay-platform` (sync-wave 0) and `agentpay` (sync-wave 1), each multi-source
(pinned OCI chart + values from git), automated with prune and self-heal (D-50). `make kind-argocd` for the rehearsal.
Terraform in `infra/terraform/eks` (D-46): S3 state with `use_lockfile`, a VPC with public subnets and no NAT gateway,
EKS with one Spot `t4g.medium` managed node group (min 1 / max 2), VPC CNI prefix delegation, the EBS CSI addon with
IRSA and gp3, an `aws_budgets_budget` alarm, SSM SecureString parameters turned into the `agentpay-secrets` Kubernetes
Secret (D-48), and a minimal Argo CD (`helm_release`) plus the root Application (D-50). `make k8s-secrets` (kind),
`make eks-up`, `make eks-down`. CI holds no AWS credentials. Commands and runbooks: [deployment.md](deployment.md).

**What you'll learn.**
- How a Helm chart is structured (templates, helpers, values layering, schema, hooks, tests) by writing every template
  yourself, and why stateful pieces and the app go in separate charts with separate release cadences.
- What OCI artifacts are and why pinning a chart version makes a deploy reproducible (D-45).
- How GitOps changes the release model: git is the desired state, a merge is a deploy, a revert is a rollback, and a
  `kubectl` edit is drift that gets undone (D-50).
- How Argo CD orders work (sync waves, PreSync/PostSync hooks, health checks) and how Helm hooks map onto it.
- What the smallest useful EKS cluster costs, what it leaves behind if you forget it (NAT, volumes, ENIs), and how
  IRSA, prefix delegation and remote state with a lock file work in a real account.

**Exit criteria**
1. The `pr.yml` chart job (`helm lint` on every values file of both charts, `helm template | kubeconform -strict`, and
   `kubeconform` on `infra/gitops/` with the Argo CD CRD schemas) is green; a planted bad value is rejected by
   `values.schema.json` and a planted floating `targetRevision` fails the job.
2. `release.yml` on a tag publishes multi-arch images and both charts; `helm show chart
   oci://ghcr.io/bibekgupta3333/charts/{agentpay-platform,agentpay} --version X.Y.Z` works from a clean machine,
   `docker buildx imagetools inspect` lists `linux/amd64` and `linux/arm64`, and the bump PR is opened automatically.
3. `make kind-up` (plain Helm) installs both charts on a **fresh** cluster, the migrate Job completes before app pods
   are ready, `helm test agentpay` passes, one mock purchase settles and `make audit` is clean; the kind smoke job in
   `nightly.yml` is green.
4. `make kind-argocd`: all three Applications Synced/Healthy; `TestArgoWaveOrder` shows `agentpay-platform` Healthy
   before `agentpay` syncs and the PreSync migrate Job completing first; the PostSync smoke purchase succeeds;
   `TestArgoDriftSelfHeal` and `TestArgoRollbackByRevert` are green on kind.
5. `terraform plan` for `infra/terraform/eks` uses the S3 backend with `use_lockfile`, shows no NAT gateway, one Spot
   `t4g.medium` node group (min 1 / max 2), the EBS CSI addon with an IRSA role and an `aws_budgets_budget`; the summed
   requests of both charts and Argo CD are shown against one node's allocatable (D-46); the budget alert email has
   been received once.
6. On EKS, the first deploy is a **merged bump PR**: `argocd app list` screenshot with every Application Synced/Healthy
   at the pinned version, and a **real Base Sepolia payment** made through the EKS deployment has its tx hash recorded
   here.
7. On EKS, a `kubectl scale` drift is reverted by self-heal, and a `git revert` of the bump commit rolls back to the
   previous pinned version (Application history linked for both).
8. `make eks-down` runs the verified teardown order and leaves `terraform state list` empty and no orphaned EBS
   volumes, ENIs or load balancers; the state bucket and the budget remain; hours up and cost are recorded in memory.md.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–8 | |

### M7 — Demo day and v1.0 (0.5 week)

**Goal.** Show the finished system on a real AWS cluster, deployed by Argo CD: the four demo scenarios pass, failures
are injected live without breaking a money invariant, one real Base Sepolia payment is made, then v1.0 is tagged and
the cluster is destroyed.

**What you build.** `docs/demo.md`, the step-by-step demo script, and a README walkthrough. A rehearsal of the live
failures on compose and kind. The release candidate on EKS via its bump PR, with `values-eks.yaml` enabling
`mockfacilitator` and `DEMO_MODE` (D-51). One real payment locally with `FACILITATOR=public`. The `v1.0.0` tag, then
`make eks-down`.

**What you'll learn.**
- The difference between a process crash (failpoint) and a pod being rescheduled (`kubectl delete pod`), and why the
  same persist-before-acting rules cover both.
- How to run a demo that is evidence rather than a show: every step has a check that could go red.

**Exit criteria**
1. `docs/demo.md` and the README walkthrough work on a clean clone (`make up`, `make demo` exit 0).
2. The live failures were rehearsed on compose and kind: Redis stopped and the `worker` pod deleted mid-`make demo`,
   every check still passes and `make audit` is clean.
3. One **real Base Sepolia payment** made locally (`FACILITATOR=public`, `make testnet-smoke`) on the release
   candidate; its tx hash is recorded here.
4. On EKS, the RC was released by merging its bump PR: `argocd app list` screenshot with every Application
   Synced/Healthy at the pinned version.
5. **All four demo scenarios pass on EKS**: screenshots of the Demo screen with every check green and `make demo`
   exit 0 against the EKS api; `agentpayd audit` clean.
6. The failures shown live on EKS (Redis down, `kubectl delete pod` on the `worker` mid-run) leave every check green
   and the audit clean; screenshots linked.
7. `pr.yml`, `nightly.yml` and `release.yml` are green on the release commit; chart and images `1.0.0` are in GHCR;
   `v1.0.0` is tagged and its bump PR merged.
8. `make eks-down` leaves `terraform state list` empty and no orphaned EBS volumes, ENIs or load balancers; the
   Budgets alarm remains; hours up and cost are recorded in memory.md.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–8 | |

---

## 4. Risks

| Risk | What to do about it |
|------|---------------------|
| Public facilitator is down, rate-limited, or doesn't support `exact` on `eip155:84532` | Everything except the testnet smoke runs on `mockfacilitator` (D-04), so work never blocks. If the public one stays unusable, run a self-hosted facilitator (open-source reference implementation) against Base Sepolia behind the same `Facilitator` interface, and record the change in D-04. |
| Faucet limits (little USDC per day) | Payments are cents; one faucet drip covers hundreds of smoke runs. Fund a few EOAs early in M1, never run tests or the demo on testnet, and keep testnet runs to the smoke tests (M1, M6 on EKS, the release candidate locally in M7) and the daily report. |
| EIP-712 domain mismatch (wrong `name`/`version`/`chainId`/contract) makes every signature invalid | Read `name` and `version` from the contract, test against an independent vector (`TestTypedDataHashVector`), and verify signatures locally in `mockfacilitator` before touching the chain. Add any failing real-world case as a regression vector. |
| **Real AWS cost** (the EKS control plane bills hourly whether or not anything runs; volumes and ENIs can outlive the cluster; a forgotten weekend costs more than the whole project) | The `aws_budgets_budget` alarm (default USD 30/month, email) is required, not optional, and lives outside `make eks-down` so it survives teardown (D-46, WBS 6.4.5). EKS exists only for a session: `make eks-up`, demo, `make eks-down` the same day, then check `terraform state list` is empty and no EBS volumes or ENIs remain (WBS 6.5.5). No NAT gateway and no load balancer by default (D-46). Rehearse everything on kind first (WBS 6.3) so the cluster is never up while debugging. |
| **Argo CD on a tiny node** (controller and repo-server OOM-killed or evicted on a 4 GiB Spot node shared with Postgres, NATS and the app) | Minimal Argo CD shape from D-50 (one replica each, dex, notifications and applicationset off) with explicit requests **and limits**; the request sum of both charts plus Argo CD is checked by a script against the node's allocatable (WBS 6.1.7). If it does not fit or OOMs in the kind rehearsal, raise Argo CD's limits and let the node group scale to its second node (allowed by D-46, sum shown in deployment.md); never add Argo CD HA (D-07). |
| **State bucket lost or locked** (bucket deleted, versioning off, or a stale `use_lockfile` lock after a crashed apply) | The bucket is created once, versioned and encrypted, and kept when the cluster is destroyed (D-46); never managed by the EKS state itself. A stale lock is cleared with `terraform force-unlock` only after checking no apply is running. If state is lost while the cluster exists, delete the cluster's resources by tag before re-creating (runbook in deployment.md). The state contains the Kubernetes Secret values read from SSM (D-48), so the bucket blocks public access and stays private. |
| **Accidental prune of PVCs** (a values or Application change makes Argo CD prune the Postgres or NATS volume, or a reverted commit drops the platform app) | `Prune=false` on the platform PVCs (D-50); StatefulSet claims are not owned by Argo CD anyway; testnet data and the nightly `pg_dump` limit the blast radius (D-47). A `Retain` reclaim policy on gp3 was considered: it protects data but leaves EBS volumes behind on `make eks-down`, so the default stays `Delete` and teardown deletes PVCs explicitly (WBS 6.5.5). `argocd app diff` before merging a bump that touches the platform chart (WBS 6.3.4). |
| **GHCR rate limits or visibility** (packages are private by default, so Argo CD and kind cannot pull charts or images; anonymous pulls can be throttled) | Set every GHCR package to public in the first release (WBS 6.2.3) and verify with `helm show chart` and `docker pull` from a clean machine without login. If the registry must stay private, add a read-only pull secret / Argo CD repository credential (created by Terraform from SSM, never in git) or switch to ECR (D-45). Pin versions so a pull is cached once per node. |
| **Spot reclaim** takes the only node (and with it Postgres, NATS and every pod) mid-demo | Accepted for a sandbox: max 2 lets a replacement node come up; Postgres and NATS data sit on gp3 PVCs that reattach (same AZ). Persist-before-acting (D-14) and `UNKNOWN` handling make a reclaim look like a crash, which the kill suite (WBS 3.3.2) and the rehearsed `worker` pod kill (WBS 7.1.2) already cover. For a demo that must not be interrupted, switch the node group to On-Demand for the day (one Terraform variable). |
| **arm64 image issues** (an image or base layer without an arm64 variant, or a cgo dependency that won't cross-compile) | Build with `CGO_ENABLED=0` and distroless multi-arch bases; `docker buildx imagetools inspect` in the release job fails the build if a platform is missing; the arm64 image is started under emulation in CI (WBS 6.2.1). Third-party images limited to `postgres`, `redis`, `nats` and `curl`, all published multi-arch. |
| **NATS chart version drift** (a new official chart changes values keys or the JetStream defaults) | Pin the dependency version in `Chart.yaml` and commit `Chart.lock`; upgrade it only in its own PR with `helm template` diffed before and after; `kubeconform` and the kind smoke test catch a broken render. |
| Hook ordering: migrations vs. Postgres, and Helm hooks under Argo CD | Settled in D-44: Postgres lives in the platform chart (sync-wave 0), so the app chart's migrate Job is a plain `pre-install,pre-upgrade` hook that Argo CD runs as PreSync. Verify on a fresh kind cluster, not only an upgrade (WBS 6.1.6), and observe the wave order under Argo CD (WBS 6.3.3). Argo CD does not run `helm test` hooks, so the post-sync check is a PostSync Job (WBS 6.1.9). |
| Scope creep (nice ideas eat the six and a half weeks) | D-07 is the guard. New ideas go to WBS `post-1.0` with a reason. The features trimmed on 2026-11-29 (webhooks, MCP, approvals, marketplace admin, simulator, k6, tracing) stay out; so do LLM mode, extra screens, External Secrets and Argo CD extras (Image Updater, Rollouts, ApplicationSets, notifications). If a milestone overruns by more than half its size, cut optional leaves before starting the next milestone. |
| Leaf count is high for six and a half weeks (168 leaves; M6 has 33 in 1.5 weeks, M5 25 in 1 week, M3 20 in 0.5 week) | Most leaves are a few hours. Do the safety leaves (M2, the M3 fault and kill suites, the four demo scenarios) fully; trim polish first (Demo screen styling, README polish; the EKS demo can reuse the M6 install). GitOps polish (Argo CD notifications, UI ingress, a PostSync purchase on EKS) is already in `post-1.0`. Demo GIF and article outlines are already in `post-1.0`. |
| Concurrency or crash bugs that tests miss | Every safety check has a planted failure (testing.md §7). `make audit` runs after every integration, fault and outage run and after every `make demo`. Never re-run a red safety test until it is green; investigate first. |
| Reconciler can't decide because the RPC endpoint is flaky | `UNKNOWN` keeps the budget reserved (D-17); waiting is always safe. Retry RPC with backoff; the short `validBefore` window (D-19) bounds how long a payment stays unknown. |
| **Demo fails in front of an audience** (a timing-sensitive scenario such as `concurrent-burst` or `settlement-timeout` flakes, or the stack is left dirty by an earlier run) | Every scenario starts with `POST /v1/admin/demo/reset` (fresh demo agent and budget); the reconciler is nudged by `reconcile-trigger` instead of waiting for a poll; the demo agent's rate-limit burst and daily limit are set so they never shape `concurrent-burst`; `make demo` runs on every PR, so a flaky scenario is found long before demo day. Rehearse the full script on kind (WBS 7.1.2) before `make eks-up`. A flaky check is treated as a failing one. |
| **Demo code reaches a non-sandbox build** (`DEMO_MODE` on by accident exposes reset endpoints) | `DEMO_MODE` defaults to `false`; without it the runner is not constructed and the routes are not registered (`TestDemoModeOffByDefault`, with a planted default of `true` that must fail it, testing.md §7). The project is testnet-only anyway (D-06). |
| Losing context between work sessions | Keep `memory.md` and `CHANGELOG.md` up to date at every milestone exit; tick WBS leaves in the PR that does the work. |

---

## 5. Definition of Done for v1.0

`v1.0.0` is tagged when all of these hold, each with a link to a CI run, test, `make` output or artifact:

- [ ] M0–M7 exit criteria all met, and WBS.md fully ticked (or leftover items moved to `post-1.0` with a reason).
- [ ] No `Open` decisions remain in design-decisions.md (D-41 decided); D-19 is `Decided`.
- [ ] Zero overspend: `TestConcurrentReservationsNeverOverspend` green on the release commit, and its planted failure
      still fails.
- [ ] Zero duplicate settlements: `TestIdempotencyConcurrentSameKey` and `TestRetryStormNoDuplicateSettlement` green.
- [ ] Crash and timeout recovery: `TestKillAtEachCrashPoint` and the four `TestFault*` facilitator tests green in
      `nightly.yml`.
- [ ] Dependency outages: `TestPurchaseSucceedsWhenRedisDown`, `TestOutboxDrainsAfterNatsOutage`,
      `TestRelayCrashAfterPublishNoDuplicateDelivery` and `TestConsumerRedeliveryIsIdempotent` green. Redis never holds
      budgets, idempotency or payment state (D-42).
- [ ] Ledger always balances: `make audit` (INV-1..INV-6) exits 0 after the integration suite, the fault suite, the
      outage tests and every `make demo` run.
- [ ] Demo (D-51): the five `TestDemo*` tests green; `make demo` passes all four scenarios in the `pr.yml` smoke job
      on the release commit; `DEMO_MODE` is off unless set (`TestDemoModeOffByDefault`).
- [ ] Kubernetes: both charts `1.0.0` and multi-arch images in GHCR; `helm lint`, `kubeconform` (charts and
      `infra/gitops/`) and the kind smoke test green; the Argo CD rehearsal on kind green (wave order, drift,
      rollback).
- [ ] **All four demo scenarios pass on EKS via Argo CD:** the release reached EKS by merging its bump PR, every
      Application was Synced/Healthy at the pinned version, the Demo screen showed every check green (screenshots),
      the live failures (Redis down, `worker` pod deleted) left the checks green, and no deploy step used AWS or
      cluster credentials in CI.
- [ ] At least three real Base Sepolia payments with tx hashes (M1, M6 on EKS, and locally on the release candidate),
      and one daily report with 0 mismatches.
- [ ] EKS torn down after the demo with `make eks-down`: `terraform state list` empty, no orphaned volumes, ENIs or
      load balancers, the Budgets alarm still in place, and the cost of each EKS session recorded in memory.md.
- [ ] Dashboard: the four screens (Overview, Agents, Transactions + Payment detail, Demo) work against `make up` and
      against the kind install.
- [ ] `pr.yml`, `nightly.yml` and `release.yml` green on the release commit.
- [ ] Docs match what was built (final docs pass, WBS 7.1.4), including [deployment.md](deployment.md) and
      `docs/demo.md`. README walkthrough works on a clean clone. Known limitations listed: testnet only, custodial
      encrypted keys, single admin token, single Spot node on EKS, minimal non-HA Argo CD, logs and metrics only (no
      tracing), everything in D-07.
- [ ] `CHANGELOG.md` has a `1.0.0` section. `memory.md` has a lessons-learned section.
