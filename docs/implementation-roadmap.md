# Implementation Roadmap

AgentPay is a **learning and portfolio project**: payment infrastructure that lets autonomous AI agents buy access to
paid APIs over x402 V2, inside budgets and spending policies, with a ledger that always balances. It runs on Base
Sepolia testnet only (D-06). **Simple beats clever**: one Go monolith (D-01) run as `api`, `gateway` and `worker`
modes, a Python agent, a Next.js dashboard, Postgres, Redis as a cache and rate limiter (D-42), NATS JetStream for
events (D-43), one Helm chart (D-44) installed on kind and on a minimal single-node EKS cluster (D-46). Infrastructure is
real but sized to the minimum that works, and EKS exists only while a demo runs.

This document splits the work into eight milestones (M0–M7). Each one has a goal, what you build, what you'll learn,
testable exit criteria, and a rough size in weeks. The task-level checklist is [WBS.md](../WBS.md) at the repo root.
Decisions are cited by ID from [design-decisions.md](design-decisions.md), which is binding: if this document and
design-decisions.md disagree, design-decisions.md wins and this document gets fixed.

Related: [architecture.md](architecture.md), [system-design.md](system-design.md), [api-design.md](api-design.md),
[data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md), [wireframes.md](wireframes.md),
[testing.md](testing.md), [deployment.md](deployment.md).

> **Ground rules**
> 1. A milestone is done when every exit criterion passes and has a linked test name, CI run, `make` target output or
>    committed artifact (tx hash, k6 summary, screenshot, `helm list` output). "It worked on my machine" is not evidence.
> 2. Safety tests are never removed. Each milestone adds to the unit, integration, fault and invariant suites
>    ([testing.md](testing.md)). A failing safety test stops feature work until it is fixed.
> 3. Scope is guarded by D-07. Anything on its "not in v1" list, or not needed for an exit criterion, goes to the
>    WBS `post-1.0` section.
> 4. Weeks are rough, for one person working steadily. Open decisions: D-41 (license) before M0 ends. D-19 is
>    `Proposed` and becomes `Decided` (or changes) in M2. D-38 (ECS) is superseded by D-46 (EKS).
> 5. Every milestone ends by re-reading the docs it touched against the code (the docs-sync leaf in each WBS section).
>    Docs written before the code drift from the plan; the code is what shipped.
> 6. **Cloud costs money only while it exists.** EKS is created for a session and destroyed with `make eks-down` the
>    same day (D-46). Everything else runs on compose or kind for free.

---

## 1. Overview

| Milestone | Theme | Key decisions | Weeks |
|-----------|-------|---------------|-------|
| **M0** | Repo setup, tooling, skeleton, local stack (Postgres, Redis, NATS), `agentpayd` modes | D-01, D-06, D-08, D-29, D-30, D-32, D-36, D-37, D-39, D-41 | 0.5 |
| **M1** | Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API | D-02–D-05, D-16, D-20, D-21, D-24, D-33, D-34 | 1 |
| **M2** | Financial core: ledger, payment state machine, idempotency, atomic budget reservation | D-09–D-17, D-19, D-31 | 1 |
| **M3** | Agentic platform: marketplace, policy engine, multi-agent, reconciliation, Redis limiter and catalog cache | D-18, D-22, D-23, D-24, D-42 | 1 |
| **M4** | Events and tools: transactional outbox → NATS JetStream, webhooks, MCP server | D-25, D-26, D-27, D-43 | 0.5 |
| **M5** | Dashboard: Next.js operator console and stats API | D-28, D-33, D-42 | 1 |
| **M6** | Kubernetes: Helm chart, OCI chart store, kind, minimal EKS via Terraform | D-37, D-44, D-45, D-46, D-47, D-48 | 1 |
| **M7** | Reliability and v1.0: failure injection (incl. Redis/NATS outages, pod kills), k6, tracing, demo | D-34, D-35 | 1 |
| | | **Total** | **7** |

### 1.1 Project test targets

These come from the project pitch. They are **targets the tests are designed to check, not benchmarks that have been
achieved**. Each one becomes a real number only when the linked test or run is green and its evidence is linked in the
milestone's "Exit evidence" table.

| Target | Checked by | Milestone |
|--------|-----------|-----------|
| 1,000 concurrent agents | k6 profile with 1,000 VUs, one agent key each, against the kind install (`make load`) | M7 |
| 100,000 simulated payments | Same k6 run, through `mockfacilitator`, `make audit` clean afterwards | M7 |
| Zero duplicate settlements during retry testing | `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement`, INV-4 | M2, M7 |
| Zero overspend under concurrency | `TestConcurrentReservationsNeverOverspend` (1,000 goroutines, D-12), INV-3 | M2 |
| Recovery from gateway crash and settlement timeouts | `TestKillAtEachCrashPoint`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse`, `TestPodKillKind` | M2, M3, M7 |
| Purchases unaffected by Redis or NATS outages | `TestPurchaseSucceedsWhenRedisDown`, `TestOutboxDrainsAfterNatsOutage`, `TestFault*OutageUnderLoad` | M3, M4, M7 |
| Gateway overhead p95 < 50 ms, excluding upstream and chain | `agentpay_gateway_overhead_seconds` histogram under the k6 run (mock facilitator, zero-delay upstream) | M7 |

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
    M6 Helm, OCI store, kind, EKS        :m6, after m5, 7d
    M7 Faults, outages, k6, tracing, v1.0 :m7, after m6, 7d

    section Milestones
    v0.1 first testnet payment           :milestone, after m1, 0d
    v0.2 money is safe                   :milestone, after m2, 0d
    v0.6 first payment on EKS            :milestone, after m6, 0d
    v1.0                                 :milestone, after m7, 0d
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
    M5 --> M6[M6 Kubernetes: Helm, kind, EKS]
    M6 --> M7[M7 Reliability, v1.0]
```

Why this order:
- **M1 before M2.** Touch the real protocol and the real chain first. EIP-712 domain mistakes and facilitator quirks
  are the biggest unknowns, and the financial core is easier to design once the slice works end to end.
- **M2 before M3.** The policy engine and the reconciler both act on payments in the state machine; the reconciler only
  makes sense once `UNKNOWN` exists (D-17, D-18).
- **M4 after M3.** Outbox events are emitted on state transitions, which must exist and be stable first (D-25).
- **M5 after M4.** The dashboard reads every admin API, including reconciliation and webhooks.
- **Redis in M3, NATS in M4.** Each arrives with the first feature that needs it (rate limiting next to the policy
  engine; JetStream next to the outbox). Compose runs both from M0 so CI and the local stack never change shape.
- **M6 after M5.** The chart packages every component, including the dashboard, so it is written once against a
  complete system rather than chased through each milestone.
- **M7 last.** Failure injection, pod kills and load tests exercise the whole system on compose and kind, and their
  results are the v1.0 evidence.

---

## 3. Milestones

Exit criteria that mention faults, failpoints or invariants use the harnesses in [testing.md](testing.md). Each exit
criterion names the test, `make` target or artifact that proves it.

### M0 — Repo setup, tooling, skeleton, local stack (0.5 week)

**Goal.** Clone, run `make up` and `make all`, and get lint, tests, migrations and CI passing locally and on GitHub,
with the full local dependency set (Postgres, Redis, NATS) running from day one.

**What you build.** Go module (D-39), license (D-41), the directory layout from design-decisions.md with stub binaries,
the `agentpayd` mode skeleton `api|gateway|worker|all|migrate` (D-01), Makefile (`help all fmt fmt-check lint test
test-integration race build up down migrate audit clean`), golangci-lint with a `forbidigo` rule against `time.Now` in
domain packages (D-30, D-32), `pr.yml` with Postgres, Redis and NATS service containers (D-37), docker compose with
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
risky payments wait for a human; payments with an unknown outcome are resolved against the chain; a noisy agent is
rate-limited without Redis ever becoming part of money correctness.

**What you build.** Marketplace API and catalog-driven gateway routes (D-24). The policy engine: pure rules, ordered
evaluation, reason codes, a dry-run endpoint (D-22). Human approval (D-23). Agent management endpoints. The reconciler
in the worker using USDC `authorizationState` (D-18), tx hash lookup, and the daily settled-vs-on-chain report. Redis
(D-42): a per-agent token bucket in one Lua script returning `429 rate_limited`, failing **open** when Redis is down,
and a 60 s catalog cache invalidated on write, both behind `ratelimit.Limiter` / `cache.Cache` interfaces.

**What you'll learn.**
- How to keep business rules as data plus pure functions, so they are easy to test and explain.
- How to resolve an uncertain outcome from an external source of truth instead of guessing (never release on a
  guess, D-17).
- Why a Lua script makes a Redis token bucket atomic, and why a cache may fail open while a budget may not (D-12, D-42).

**Exit criteria**
1. Every policy rule has a table test with boundaries; `TestEvaluateOrder` is green and fails with the planted rule
   swap (WBS 3.2.6).
2. `TestPolicyDeniedWritesNoLedger`, `TestEvaluateDryRunHasNoSideEffects` and `TestApprovalFlow` are green.
3. `TestAgentsIsolated` (3 agents in parallel) and `TestNewServiceRoutableWithoutRestart` are green.
4. `TestReconcileBranches` (all three D-18 branches, fake clock) and `TestSettleLostResponseReconcilesToSettled` are
   green.
5. One daily report run against Base Sepolia covering the testnet payments so far shows 0 mismatches (report output
   committed as an artifact).
6. `TestTokenBucketLua`, `TestRateLimited429NoPaymentRow`, `TestCatalogCacheInvalidatedOnWrite` and
   `TestPurchaseSucceedsWhenRedisDown` (Redis container stopped; purchases settle, fail-open metric increments) are
   green.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–6 | |

### M4 — Events and tools (0.5 week)

**Goal.** Other systems hear about payments reliably through NATS JetStream, the payment path never waits on the
broker, and an LLM agent can pay through MCP tools.

**What you build.** Transactional outbox and a `SKIP LOCKED` relay in the worker that publishes to JetStream with
`Nats-Msg-Id = event_id` (D-25). Stream `AGENTPAY_EVENTS` set up idempotently on worker start, and durable consumers
`webhooks`, `reconcile-trigger` and `stats`, each idempotent on `event_id` (D-43). Webhooks with HMAC-SHA256
signatures, exponential backoff, dead-lettering after 8 attempts and manual replay (D-26). `cmd/agentpay-mcp`, our own
stdio JSON-RPC MCP server with `list_services`, `get_budget` and `purchase` (D-27).

**What you'll learn.**
- Why "write the event in the same transaction" removes the dual-write problem, and why the outbox stays even with a
  broker (a publish can't commit atomically with Postgres).
- What at-least-once delivery means end to end: broker dedupe window on publish, `event_id` dedupe in every consumer.
- How small the MCP protocol really is underneath.

**Exit criteria**
1. `TestOutboxSameTransaction` and `TestTwoRelaysNeverDoubleClaim` are green.
2. `TestEnsureStreamIdempotent`, `TestRelayCrashAfterPublishNoDuplicateDelivery` and
   `TestConsumerRedeliveryIsIdempotent` are green.
3. `TestOutboxDrainsAfterNatsOutage` is green: with NATS stopped, purchases still settle and the outbox backs up; after
   restart it drains with no lost and no duplicated delivery.
4. `TestWebhookSignatureVector`, `TestDeliveryGoesDeadAfter8` and `TestReplayKeepsEventID` are green.
5. `TestMCPTranscriptGolden` and `TestMCPToolsCall` are green, and a transcript of one paid call from a real MCP
   client is committed.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–5 | |

### M5 — Dashboard (1 week)

**Goal.** An operator can see and run everything from a browser: agents, budgets, policies, the marketplace, payments
with their ledger, reconciliation, webhooks, and an agent simulator for demos.

**What you build.** Stats and admin list APIs (stats cached 30 s in Redis, refreshed by the `stats` consumer, D-42,
D-43). A Next.js App Router + TypeScript app in `web/` with our own components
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

### M6 — Kubernetes (1 week)

**Goal.** The same system that runs in compose installs from a versioned chart in an OCI registry onto kind and onto a
minimal EKS cluster, makes one real testnet payment there, and is torn down again with the cost recorded.

**What you build.** One umbrella Helm chart `deploy/helm/agentpay` (D-44) with our own templates for `api`, `gateway`,
`worker`, `web`, `demo-merchant`, `mockfacilitator` (optional), Redis and Postgres, and the official `nats` chart as the
only dependency. A `post-install,pre-upgrade` migrate hook Job (D-44), a nightly `pg_dump` CronJob (D-47), `values.yaml`,
`values-kind.yaml`, `values-eks.yaml` and a `values.schema.json`, plus a `helm test` pod that hits `/readyz`. Every pod
has requests/limits, probes and runs as non-root. Multi-arch (amd64 + arm64) images and a tag-triggered release that
pushes images and the chart to GHCR (D-37, D-45). `helm lint` + `kubeconform` in `pr.yml` and a kind smoke test in
`nightly.yml`. Terraform for EKS (D-46): VPC with public subnets and no NAT gateway, one Spot `t4g.medium` managed node
group (min 1 / max 2), gp3 and the EBS CSI driver. `make k8s-secrets` (D-48), `make eks-up`, `make eks-down`. Commands
and runbooks: [deployment.md](deployment.md).

**What you'll learn.**
- How a Helm chart is structured (templates, helpers, values layering, schema, hooks, tests) by writing every template
  yourself instead of wrapping third-party charts.
- What OCI artifacts are and why pinning a chart version makes a deploy reproducible (D-45).
- What the smallest useful EKS cluster costs and what it leaves behind if you forget it (NAT, volumes, ENIs).
- How Helm hook ordering interacts with dependencies inside the same release (migrations vs. in-cluster Postgres).

**Exit criteria**
1. The `pr.yml` chart job (`helm lint` on every values file, `helm template | kubeconform -strict`) is green, and a
   planted bad value is rejected by `values.schema.json`.
2. `release.yml` on a tag publishes multi-arch images and the chart; `helm show chart
   oci://ghcr.io/bibekgupta3333/charts/agentpay --version X.Y.Z` works from a clean machine and `docker buildx
   imagetools inspect` lists `linux/amd64` and `linux/arm64`.
3. `make kind-up` installs the chart, the migrate Job completes, `helm test agentpay` passes, one mock purchase
   settles and `make audit` is clean; the kind smoke job in `nightly.yml` is green.
4. `terraform plan` for `deploy/terraform/eks` shows no NAT gateway and one Spot `t4g.medium` node group (min 1 / max 2);
   summed pod requests fit in ~1.2 vCPU / 2 GiB.
5. On EKS, the chart is installed **by pinned version** from GHCR, `helm test` passes, and a **real Base Sepolia
   payment** made through the EKS deployment has its tx hash recorded here.
6. `make eks-down` leaves `terraform state list` empty and no orphaned EBS volumes, ENIs or load balancers; hours up
   and cost are recorded in memory.md.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–6 | |

### M7 — Reliability and v1.0 (1 week)

**Goal.** Show, with evidence, that AgentPay keeps its promises under facilitator faults, process crashes, dependency
outages, pod kills and load, then ship v1.0.

**What you build.** The fault suite and the process-kill suite with failpoints, a retry storm test. Redis and NATS
outage tests under a purchase loop on compose, and a pod-kill test on kind (`kubectl delete pod` on each component,
one manual run on EKS). `nightly.yml` running all of it. A 1,000-agent seed command and a k6 profile for 100,000
payments against the kind install. The gateway-overhead histogram. OpenTelemetry tracing across HTTP and NATS, with
Grafana, Tempo and Prometheus in compose and as an opt-in kind overlay (local only, D-34). README with a demo, a final
docs pass, a release-candidate demo on EKS, and the v1.0 tag.

**What you'll learn.**
- How to design a failure test that would actually catch the bug (and prove it can fail).
- The difference between a process crash (failpoint) and a pod being rescheduled (`kubectl delete pod`), and why the
  same persist-before-acting rules cover both.
- How to read a load test honestly: what was measured, what was excluded, what the numbers do not say.

**Exit criteria**
1. `TestFaultVerify5xx`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse` and `TestFaultSlowUpstreamNoSettle`
   are green in `nightly.yml`, each followed by a clean `make audit`.
2. `TestKillAtEachCrashPoint` is green for every failpoint in testing.md §5.2.
3. `TestRetryStormNoDuplicateSettlement` is green (target: zero duplicate settlements).
4. `TestFaultRedisOutageUnderLoad` and `TestFaultNatsOutageUnderLoad` are green: no purchase fails because of Redis,
   every event is delivered once after NATS returns, `make audit` clean.
5. `TestPodKillKind` is green in `nightly.yml` (every payment terminal, ≤ 1 settlement per nonce, no lost outbox
   event), and one manual pod-kill run on EKS is recorded.
6. `make load` against kind: 1,000 VUs, 100,000 payments through `mockfacilitator`, k6 summary committed, `make audit`
   clean afterwards; gateway overhead p95 reported against the < 50 ms target (pass or fail recorded honestly).
7. `TestPurchaseSpans` is green and a Grafana screenshot of one purchase trace (HTTP → outbox → consumer) is linked.
8. README quick start works on a clean clone; `make testnet-smoke` on the release candidate gives a new tx hash; the
   RC chart is demoed on EKS by pinned version and torn down the same day.
9. `pr.yml`, `nightly.yml` and `release.yml` are green on the release commit; chart and images `1.0.0` are in GHCR.

**Exit evidence**

| # | Evidence |
|---|---|
| 1–9 | |

---

## 4. Risks

| Risk | What to do about it |
|------|---------------------|
| Public facilitator is down, rate-limited, or doesn't support `exact` on `eip155:84532` | Everything except the testnet smoke runs on `mockfacilitator` (D-04), so work never blocks. If the public one stays unusable, run a self-hosted facilitator (open-source reference implementation) against Base Sepolia behind the same `Facilitator` interface, and record the change in D-04. |
| Faucet limits (little USDC per day) | Payments are cents; one faucet drip covers hundreds of smoke runs. Fund a few EOAs early in M1, never run load tests on testnet, and keep testnet runs to the smoke tests (M1, M6 on EKS, release candidate) and the daily report. |
| EIP-712 domain mismatch (wrong `name`/`version`/`chainId`/contract) makes every signature invalid | Read `name` and `version` from the contract, test against an independent vector (`TestTypedDataHashVector`), and verify signatures locally in `mockfacilitator` before touching the chain. Add any failing real-world case as a regression vector. |
| **EKS cost left running** (the control plane bills hourly whether or not anything runs; volumes and ENIs can outlive the cluster) | EKS exists only for a session: `make eks-up`, demo, `make eks-down` the same day, then check `terraform state list` is empty and no EBS volumes or ENIs remain (WBS 6.3.6). No NAT gateway and no load balancer by default (D-46). **Optional:** a Terraform `aws_budgets_budget` with an email alert at a small monthly amount, kept outside the EKS module so `eks-down` doesn't delete it. |
| **Spot reclaim** takes the only node (and with it Postgres, NATS and every pod) mid-demo | Accepted for a sandbox: max 2 lets a replacement node come up; Postgres and NATS data sit on gp3 PVCs that reattach (same AZ). Persist-before-acting (D-14) and `UNKNOWN` handling make a reclaim look like a crash, which the pod-kill test (WBS 7.1.5) already covers. For a demo that must not be interrupted, switch the node group to On-Demand for the day (one Terraform variable). |
| **arm64 image issues** (an image or base layer without an arm64 variant, or a cgo dependency that won't cross-compile) | Build with `CGO_ENABLED=0` and distroless multi-arch bases; `docker buildx imagetools inspect` in the release job fails the build if a platform is missing; the arm64 image is started under emulation in CI (WBS 6.2.1). Third-party images limited to `postgres`, `redis`, `nats` and `curl`, all published multi-arch. |
| **NATS chart version drift** (a new official chart changes values keys or the JetStream defaults) | Pin the dependency version in `Chart.yaml` and commit `Chart.lock`; upgrade it only in its own PR with `helm template` diffed before and after; `kubeconform` and the kind smoke test catch a broken render. |
| Helm hook ordering with in-cluster Postgres | Settled in D-44 (`post-install,pre-upgrade`); verify on a fresh kind cluster, not only an upgrade (WBS 6.1.5). |
| Scope creep (nice ideas eat the seven weeks) | D-07 is the guard. New ideas go to WBS `post-1.0` with a reason. LLM mode, extra screens, Grafana on EKS and External Secrets are out. If a milestone overruns by more than half its size, cut optional leaves before starting the next milestone. |
| Leaf count is high for seven weeks (168 leaves; M6 has 21 in one week) | Most leaves are a few hours. Do the safety leaves (M2, M7 faults and outages) fully; trim polish first (EKS RC demo can reuse the M6 install, README polish). Demo GIF and article outlines are already in `post-1.0`. |
| Concurrency or crash bugs that tests miss | Every safety check has a planted failure (testing.md §7). `make audit` runs after every integration, fault, outage, pod-kill and load run. Never re-run a red safety test until it is green; investigate first. |
| Reconciler can't decide because the RPC endpoint is flaky | `UNKNOWN` keeps the budget reserved (D-17); waiting is always safe. Retry RPC with backoff; the short `validBefore` window (D-19) bounds how long a payment stays unknown. |
| kind on a laptop is too small for the 1,000-VU k6 run | Run k6 from the host against a port-forwarded gateway; raise only the pods k6 hits; if the laptop is the bottleneck, record that honestly in the k6 summary rather than moving the load test to EKS (cost). |
| Losing context between work sessions | Keep `memory.md` and `CHANGELOG.md` up to date at every milestone exit; tick WBS leaves in the PR that does the work. |

---

## 5. Definition of Done for v1.0

`v1.0.0` is tagged when all of these hold, each with a link to a CI run, test, `make` output or artifact:

- [ ] M0–M7 exit criteria all met, and WBS.md fully ticked (or leftover items moved to `post-1.0` with a reason).
- [ ] No `Open` decisions remain in design-decisions.md (D-41 decided); D-19 is `Decided`.
- [ ] Zero overspend: `TestConcurrentReservationsNeverOverspend` green on the release commit, and its planted failure
      still fails.
- [ ] Zero duplicate settlements: `TestIdempotencyConcurrentSameKey`, `TestRetryStormNoDuplicateSettlement` green;
      INV-4 clean after the k6 run.
- [ ] Crash and timeout recovery: `TestKillAtEachCrashPoint`, the four `TestFault*` facilitator tests and
      `TestPodKillKind` green in `nightly.yml`.
- [ ] Dependency outages: `TestPurchaseSucceedsWhenRedisDown`, `TestOutboxDrainsAfterNatsOutage`,
      `TestRelayCrashAfterPublishNoDuplicateDelivery`, `TestConsumerRedeliveryIsIdempotent` and the two
      `TestFault*OutageUnderLoad` tests green. Redis never holds budgets, idempotency or payment state (D-42).
- [ ] Ledger always balances: `make audit` (INV-1..INV-6) exits 0 after the integration suite, the fault suite, the
      outage and pod-kill tests and the 100,000-payment k6 run.
- [ ] Load targets checked (targets, not promises): k6 summary for 1,000 VUs / 100,000 payments against kind committed;
      gateway overhead p95 recorded against the < 50 ms target, excluding upstream and chain.
- [ ] Kubernetes: chart `1.0.0` and multi-arch images in GHCR; `helm lint`, `kubeconform` and the kind smoke test
      green; `helm test` passed on EKS with a pinned chart version.
- [ ] At least three real Base Sepolia payments with tx hashes (M1, M6 on EKS, and the release candidate), and one
      daily report with 0 mismatches.
- [ ] EKS torn down after the last demo: `terraform state list` empty, no orphaned volumes, ENIs or load balancers, and
      the cost of each EKS session recorded in memory.md.
- [ ] Dashboard: all eight wireframe screens work against `make up` and against the kind install.
- [ ] MCP: one paid call from a real MCP client, transcript committed.
- [ ] `pr.yml`, `nightly.yml` and `release.yml` green on the release commit.
- [ ] Docs match what was built (final docs pass, WBS 7.4.2), including [deployment.md](deployment.md). README quick
      start works on a clean clone. Known limitations listed: testnet only, custodial encrypted keys, single admin
      token, single Spot node on EKS, Grafana/Tempo local only, everything in D-07.
- [ ] `CHANGELOG.md` has a `1.0.0` section. `memory.md` has a lessons-learned section.
