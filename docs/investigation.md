# Initial Investigation and Analysis

> Date: 2026-11-28. Status: planning, no code yet. Outcome: the binding decisions in
> [`design-decisions.md`](design-decisions.md). This file records *why* the plan looks the way it does.

## 1. The problem in one paragraph

APIs today assume a human customer: sign up, add a card, buy a plan, paste an API key. An autonomous AI agent can't do
any of that, and a human doesn't want to hand it a credit card with no limit. x402 revives HTTP `402 Payment Required`
so a server can say "this call costs 0.05 USDC" and a client can answer with a signed payment in the next request. That
solves *how to pay*. It does not solve *should this agent pay, how much has it spent, what happens when a payment's
outcome is unknown, and do the books balance*. **AgentPay is the layer that answers those questions.**

## 2. What we're actually building

Two roles in one Go binary (D-01, D-02):

| Role | Who uses it | What it does |
|------|-------------|--------------|
| **Seller gateway** | API owners (our demo merchant) | Reverse proxy that answers 402 with `PAYMENT-REQUIRED`, verifies the `PAYMENT-SIGNATURE` via a facilitator, forwards to the upstream, settles, returns `PAYMENT-RESPONSE`. |
| **Buyer broker** | AI agents (Python) | Agents ask it to buy a resource. It handles the 402, applies spending policy, reserves budget atomically, signs the USDC authorization with the agent's testnet key, retries safely, writes the ledger, and reconciles unknown outcomes. |

The buyer broker is where the senior-level engineering lives. The seller gateway exists so the demo is self-contained
and so we understand both ends of the protocol.

## 3. Reference project: what we borrow from raftkv-distributed-store

| raftkv practice | Borrowed as |
|-----------------|-------------|
| `docs/design-decisions.md` with `D-xx` IDs as the single binding source | Same file, same rules (change → edit row + CHANGELOG + citing docs) |
| `WBS.md` with milestone-numbered leaves, `→ verification`, tick with PR number | Same format, M0–M6 |
| `implementation-roadmap.md` with testable exit criteria per milestone | Same |
| `Agent.md` shared by all coding agents, `CLAUDE.md` just imports it | Same |
| `CHANGELOG.md` (Keep a Changelog) + `memory.md` (non-obvious reasoning, newest first) | Same |
| Pure core, I/O at the edges (Raft core does no I/O, no wall clock) | Pure domain functions (money, x402 codec, state machine, policy, ledger builders); `clock.Clock` injected (D-30, D-32) |
| Deterministic simulator + planted-bug tests | `mockfacilitator` with scripted faults + "every safety check has a planted failure" (D-35) |
| Invariants (INV-x) mapped to tests | INV-1..INV-6 for money (see system-design.md) |

raftkv lessons we apply up front (from its `memory.md`):

- **Bugs live in the glue**, not the core. Plan real-process tests for crash points, shutdown and retries, not only unit
  tests of pure code.
- **Every safety check needs a planted failure**, or it may pass vacuously.
- **Prove the fault happened before counting a pass** (e.g. assert the mock facilitator actually dropped the response).
- **Docs drift from the plan.** Re-read docs against code at each milestone exit (a WBS leaf per milestone).

What we borrow later: raftkv's M7 pattern of a Kubernetes milestone with kind first (our M6, plus EKS). What we do
*not* borrow: Chaos Mesh, protobuf, nightly 100k-seed simulation. AgentPay must stay simple.

## 4. Analysis of the original pitch

The pitch is good but too big for a one-person, ~6-week project. Each item was kept, simplified, or deferred:

| Pitch item | Verdict | Reason |
|------------|---------|--------|
| Go backend, modular monolith | **Keep** (D-01) | Right call; one binary, packages per module |
| Python AI agent | **Keep**, simplified | Scripted research agent by default; LLM planning is optional (D-29) |
| Next.js dashboard | **Keep**, own components (D-28) | No UI kit; hand-written SVG charts |
| x402 V2, USDC on Base Sepolia | **Keep** (D-03, D-06) | Real protocol, testnet only |
| PostgreSQL | **Keep** (D-31) | Does ledger, idempotency, locking, outbox |
| Redis | **Keep, narrow job** (D-42, revised 2026-11-28) | Rate limits and caches only; budgets stay a Postgres conditional `UPDATE` (D-12) |
| SQS / EventBridge | **Replaced by NATS JetStream** (D-43) | Same behaviour in compose/kind/EKS, ~30 MiB RAM, official Helm chart; fed by the transactional outbox (D-25) |
| ECS Fargate + Terraform | **Replaced by EKS + Helm + Argo CD** (D-44..D-50) | Real AWS deploy; two charts from an OCI store delivered by GitOps; one Spot Graviton node, no NAT, destroyed after demos |
| KMS / Secrets Manager | **Defer** behind `Signer` (D-21) | AES-GCM-encrypted keys in Postgres for the sandbox |
| OpenTelemetry + Grafana | **Post-1.0** (D-34, 2026-11-29) | Logs and Prometheus metrics are enough for a learning v1 |
| Twelve modules | **Keep, as packages** | Not services |
| MCP integration | **Post-1.0** (D-27 removed 2026-11-29) | Separate topic; NATS and the demo cover the learning goals |
| Webhooks, approvals, marketplace admin | **Post-1.0** (2026-11-29) | Repeat lessons already covered (events, state machine, CRUD) |
| Demo | **Added** (D-51) | Scripted scenarios on a Demo screen prove each engineering problem live |
| Analytics dashboard | **Keep**, minimal | Stats endpoints over Postgres |
| 4-week roadmap | **~6.5 weeks** | Adds M0 (setup) and a Kubernetes-on-AWS milestone; trimmed features pay for it |

## 5. Key technical risks and how the plan handles them

| Risk | Impact | Handling |
|------|--------|----------|
| Public facilitator doesn't support Base Sepolia, needs an API key, or changes its API | Blocks real payments | `Facilitator` interface + `mockfacilitator` (D-04). Validate in M1 week 1; fall back to a self-hosted facilitator |
| EIP-712 domain mismatch (USDC name/version on Base Sepolia) | Signatures rejected | Read domain from the 402's `extra` field and golden-test against a known-good signature |
| Settlement succeeds on chain but we crash before writing it | Double charge on retry, or lost record | Persist-before-acting (D-14), reuse the stored authorization (D-16), `UNKNOWN` keeps the reservation (D-17), reconcile via `authorizationState` (D-18) |
| Concurrent purchases overspend a budget | Financial loss | Single conditional `UPDATE` (D-12) + CHECK constraint + 1,000-goroutine test |
| Duplicate agent retries | Double charge | `Idempotency-Key` (D-15) + same nonce on chain (D-16) |
| Custodial keys | Security | Testnet only (D-06), encrypted at rest, KMS later (D-21) |
| Scope creep | Never finishes | D-07 "not in v1" list; anything new needs a decision row |
| EKS left running | Surprise AWS bill | One Spot node, no NAT/ALB by default, `make eks-down` after every demo (D-46) |
| Redis/NATS treated as truth | Lost or double money movement | Money lives only in Postgres; Redis fails open, NATS is fed by the outbox and consumers dedupe (D-42, D-43) |

## 6. The most important design insight

**The EIP-3009 nonce is our idempotency key at the blockchain layer.** Each payment gets one random nonce, stored
before signing. Any retry re-sends the *same* signed authorization, so the USDC contract will execute it at most once,
whatever our database thinks. And `authorizationState(payer, nonce)` lets the reconciler ask the chain directly whether
a payment happened. Combined with a short `validBefore` window (D-19), every `UNKNOWN` payment resolves to a definite
`SETTLED` or `FAILED` within minutes, without guessing. This turns the hardest problem in the pitch ("settlement
succeeded but the gateway crashed") into a small, testable algorithm.

## 7. Open questions (to resolve during M1)

1. ~~Which public facilitator supports `eip155:84532`?~~ **Answered:** `https://x402.org/facilitator`, no API key,
   v2 `exact` on Base Sepolia (live `/supported` check, 2026-11-28).
2. ~~`PAYMENT-RESPONSE` on settlement failure?~~ **Answered:** sent with `success: false`, `errorReason`, empty
   `transaction`; `settlement_pending` is non-terminal and carries the tx hash. ([`x402-protocol.md`](x402-protocol.md))
3. Must `accepted` in `PaymentPayload` exactly equal one `accepts[]` entry? Does the facilitator accept signature
   `v` of 0/1 as well as 27/28? Rate limits on `x402.org`? (validate in M1)
4. License (D-41).

## 8. Deliverables of this planning phase

- Binding decisions: [`design-decisions.md`](design-decisions.md)
- Architecture and behaviour: [`architecture.md`](architecture.md), [`system-design.md`](system-design.md)
- Interfaces: [`api-design.md`](api-design.md), [`data-model.md`](data-model.md), [`x402-protocol.md`](x402-protocol.md)
- Engineering rules: [`coding-standards.md`](coding-standards.md), [`testing.md`](testing.md)
- UI: [`wireframes.md`](wireframes.md) and the clickable [`wireframes/index.html`](wireframes/index.html)
- Plan: [`implementation-roadmap.md`](implementation-roadmap.md), [`../WBS.md`](../WBS.md)
- Agent and project hygiene: `Agent.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `CHANGELOG.md`, `memory.md`
