# Design Decisions

AgentPay is a **learning and portfolio project**: payment infrastructure that lets autonomous AI agents buy access to
paid APIs over the x402 V2 protocol, inside budgets and spending policies, with a ledger that always balances. It runs
on testnet only (USDC on Base Sepolia). **Simple beats clever.** The interesting work is the engineering around the
payment (budget races, duplicate protection, crash recovery, accounting), not the number of services.

Every other document builds on this one. Each decision has an ID (`D-xx`) that the other docs and code comments cite.
**Decided** means settled. **Proposed** means it is the default unless someone objects. **Open** means it must be
answered before the listed milestone. To change a decision: edit its row, log it in `CHANGELOG.md`, and update the
docs that cite it. IDs are never reused.

## Milestones

| # | Milestone | Rough size |
|---|-----------|------------|
| M0 | Repo setup, tooling, skeleton, local stack | 0.5 week |
| M1 | Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API | 1 week |
| M2 | Financial core: ledger, payment state machine, idempotency, atomic budget reservation | 1 week |
| M3 | Agentic platform: marketplace, policy engine, multi-agent, reconciliation | 1 week |
| M4 | Events and tools: transactional outbox, webhooks, MCP server | 0.5 week |
| M5 | Dashboard: Next.js operator console and stats API | 1 week |
| M6 | Reliability and v1.0: failure injection, k6 load test, tracing, optional AWS deploy | 1 week |

Task-level breakdown: [`../WBS.md`](../WBS.md). Goals, exit criteria and schedule: [`implementation-roadmap.md`](implementation-roadmap.md).

## Decisions

### Scope and shape

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-01 | Architecture | Decided | **One Go modular monolith** (`agentpayd`) with packages per module. No microservices, no message broker. Workers (reconciler, outbox dispatcher) are goroutines in the same process. | M0 |
| D-02 | Two roles in one binary | Decided | **Seller side:** an x402 reverse proxy (`internal/gateway`) in front of registered upstream APIs. **Buyer side:** a payment broker (`internal/payment`) that agents call to buy a resource; it handles the 402, policy, budget, signing, retry and ledger. The two sides share no state except the catalog. | M1 |
| D-03 | Protocol | Decided | **x402 V2** over HTTP: `PAYMENT-REQUIRED`, `PAYMENT-SIGNATURE`, `PAYMENT-RESPONSE` headers. Scheme `exact`, network `eip155:84532` (Base Sepolia), asset USDC. No proprietary 402 format. Wire details: [`x402-protocol.md`](x402-protocol.md). | M1 |
| D-04 | Facilitator | Decided | Verification and settlement go through a facilitator (`/verify`, `/settle`, `/supported`) behind a `Facilitator` interface. Two implementations: the public testnet facilitator, and our own `cmd/mockfacilitator` (no chain, scripted faults) for tests and failure injection. Exact public URL is validated in M1. | M1 |
| D-05 | Settlement ordering (seller) | Decided | Gateway order: decode → `verify` → forward to upstream → if upstream succeeds, `settle` → return response with `PAYMENT-RESPONSE`. Upstream failure means no settle (the buyer is not charged). If settle fails after the upstream succeeded, the gateway **withholds the upstream body** and returns `402` with a failed `PAYMENT-RESPONSE`; the seller absorbs that one call's cost. Rule G-1: every response produced after `/settle` was called carries `PAYMENT-RESPONSE`. | M1 |
| D-06 | Network and funds | Decided | **Testnet only.** No mainnet config path exists. Faucet USDC only. | M0 |
| D-07 | Simplicity guardrails | Decided | **Not in v1:** Redis, SQS/EventBridge, Kubernetes, multi-region, dynamic pricing, `upto` scheme, refunds, fiat, KYC, multi-tenant auth, mainnet. Each was considered; Postgres and goroutines cover v1 needs. | — |

### Money and accounting

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-08 | Money type | Decided | `money.Amount` = **int64 atomic USDC units** (6 decimals, `1 USDC = 1_000_000`). No floats anywhere in Go, SQL (`BIGINT`), JSON (decimal **string** on the wire), or the dashboard. Parsing/formatting are pure functions. | M1 |
| D-09 | Ledger | Decided | **Double-entry**, append-only `journal_entries` + `postings`. Every entry's postings sum to zero (checked in Go before insert and by a deferred SQL constraint trigger). Rows are never updated or deleted; corrections are reversing entries. | M2 |
| D-10 | Accounts | Decided | Per agent: `agent:{id}:available`, `agent:{id}:reserved`, `agent:{id}:spent`. Shared: `treasury` (funding source), `merchant:{id}:revenue` (seller side). Seller side: `chain:inbound` (counter-account) → `merchant:{id}:revenue`. Movements: fund (treasury→available), reserve (available→reserved), settle (reserved→spent), release (reserved→available). | M2 |
| D-11 | Budget counters | Decided | `budgets` row per agent (`limit`, `reserved`, `spent`) is the fast path. `limit` (column `limit_amount`, since `limit` is reserved in SQL) = **total funded**; funding raises it, so `limit - reserved - spent` is the available balance. The row and is updated **in the same DB transaction** as the ledger entry. An invariant test and a `make audit` check prove counters equal ledger balances. A CHECK `reserved + spent <= limit` backs D-12; lowering a limit below current usage is therefore rejected (by design). | M2 |
| D-12 | Atomic reservation | Decided | One conditional statement: `UPDATE budgets SET reserved = reserved + $amt WHERE agent_id = $id AND limit - spent - reserved >= $amt`. Zero rows ⇒ insufficient budget. No application locks, no Redis. Target: **zero overspend** under 1,000 concurrent requests. | M2 |

### Payments

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-13 | Payment state machine | Decided | States: `CREATED → APPROVED \| DENIED` (events `policy_allow`, `policy_deny`; `policy_needs_approval` keeps `CREATED` until an operator sends `operator_approve` / `operator_deny`, D-23), `APPROVED → RESERVED`, `RESERVED → SIGNED`, `SIGNED → SUBMITTED`, `SUBMITTED → SETTLED \| FAILED \| UNKNOWN`, `UNKNOWN → SETTLED \| FAILED` (reconciler only). `APPROVED` and `RESERVED` commit in **one transaction**; if the D-12 reservation fails, that rolls back and the payment goes `CREATED → DENIED` (`insufficient_budget`). `RESERVED \| SIGNED → FAILED` (`abandon`, releases the reservation) is used by the restart sweep when the authorization window is too short to finish (`validBefore − now < 30 s`: 20 s seller timeout plus margin); this is safe because `SUBMITTED` is durable before anything leaves the process (D-14). Terminal: `DENIED`, `SETTLED`, `FAILED`. The transition table is a **pure function** `Next(state, event) (state, error)`; illegal transitions are errors, never silently ignored. | M2 |
| D-14 | Persist before acting | Decided | Each transition is committed **before** the side effect it enables (sign, submit). A crash therefore leaves a payment in a known state that a restart or the reconciler can resume. `SUBMITTED` is written before the HTTP call to the seller. | M2 |
| D-15 | Idempotency | Decided | Agents send `Idempotency-Key` (required on `POST /v1/purchases`). Stored with a SHA-256 of the request body. Same key + same body ⇒ same payment and same response (replayed). Same key + different body ⇒ `409 idempotency_conflict`. Same key while the first request is still running ⇒ `409 request_in_progress` + `Retry-After`. Keys kept 7 days. | M2 |
| D-16 | Nonce = idempotency at the chain | Decided | The EIP-3009 nonce is **random 32 bytes generated once per payment and stored** before signing. Every retry of that payment reuses the same signed authorization, so the USDC contract itself rejects a second transfer. A new nonce is only created for a new payment. | M2 |
| D-17 | Unknown outcomes | Decided | Timeout or crash after `SUBMITTED` ⇒ `UNKNOWN`. The budget stays **reserved** (never released on a guess). A settle failure reported by the seller (`PAYMENT-RESPONSE` with `success: false`) also goes to `UNKNOWN`, because the transfer may still land. An `UNKNOWN` payment blocks a new payment for the same idempotency key. On restart, a sweep resumes `RESERVED`/`SIGNED` payments (or abandons them, D-13); a `SUBMITTED` payment is never re-sent blindly — it becomes `UNKNOWN`. | M2 |
| D-18 | Reconciliation | Decided | A reconciler goroutine polls `UNKNOWN` payments and calls USDC `authorizationState(payer, nonce)` on Base Sepolia. Used ⇒ confirm with the `AuthorizationUsed` event / stored tx hash receipt (a *canceled* nonce also reads `true`), then `SETTLED`. Store the tx hash from every settle response, even `settlement_pending` (public RPC limits `eth_getLogs` to 200 blocks). Expiry is judged by block timestamp, not our clock. Unused **and** `validBefore` passed ⇒ `FAILED` + release. Unused and still valid ⇒ check again later. Also a daily report comparing settled payments with on-chain transfers. | M3 |
| D-19 | Authorization window | Proposed | `validBefore = now + 120 s` (bounded by the seller's `maxTimeoutSeconds`). Short windows make `UNKNOWN` resolve quickly and safely. `validAfter`, `validBefore` and the nonce are stored together before signing, so re-signing after a crash yields the identical authorization. | M2 |

### Agents, keys and policy

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-20 | Agent identity | Decided | An agent is a row with an ID, name, status (`active`, `paused`) and an API key (stored as SHA-256 hash, shown once). Agents authenticate with `Authorization: Bearer <key>`. The operator console uses a single admin token from config (localhost sandbox). | M1 |
| D-21 | Wallets and signing | Decided | Each agent has its own testnet EOA. Private keys live behind a `Signer` interface. v1: AES-GCM-encrypted keys in Postgres with the master key from env (sandbox custodial, testnet only). AWS KMS signer is a post-1.0 option behind the same interface. Agents never see private keys; this is what lets the policy engine sit in the signing path. **Signing allowlist:** the signer refuses unless network = `eip155:84532`, asset = Base Sepolia USDC, and EIP-712 domain = `name "USDC"`, `version "2"` (not "USD Coin"). | M1 |
| D-22 | Policy engine | Decided | Policies are **data** (JSON per agent) evaluated by **pure functions**: per-transaction max, daily limit, merchant/service allowlist, network/asset allowlist, approval threshold. `Evaluate(policy, request, usage) Decision` returns allow/deny/needs_approval with a reason code. Order: status → allowlist → per-tx → daily → threshold. A "day" is the UTC calendar day. The daily limit is **soft** under concurrency (usage is read before reserving); only the D-12 total budget is a hard guarantee. | M3 |
| D-23 | Human approval | Decided | Above the approval threshold a payment waits in `CREATED` with decision `needs_approval`; an operator approves or denies in the console. No auto-escalation. | M3 |
| D-24 | Marketplace | Decided | `services` table: name, description, upstream URL, gateway path, price (`money.Amount`), `payTo`, network, asset, merchant ID. Agents discover via `GET /v1/services`. Prices are fixed per call. The broker probes the seller for its 402 **before** creating the payment; if the seller's requirements don't match the catalog (price, payTo, network, asset) the purchase fails with `price_mismatch`. | M3 |

### Events, tools, UI

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-25 | Events | Decided | **Transactional outbox:** domain events (`payment.settled`, `payment.failed`, `payment.denied`, `payment.unknown`) are inserted in the same transaction as the state change. A dispatcher goroutine claims rows with `FOR UPDATE SKIP LOCKED`. | M4 |
| D-26 | Webhooks | Decided | At-least-once delivery, HMAC-SHA256 signature header, exponential backoff (max 8 attempts), then `dead`. Consumers dedupe on event ID. Manual replay from the console. | M4 |
| D-27 | MCP server | Decided | `cmd/agentpay-mcp`: a small stdio JSON-RPC MCP server written by us (`initialize`, `tools/list`, `tools/call`). Tools: `list_services`, `get_budget`, `purchase`. It calls the AgentPay HTTP API with the agent's key. | M4 |
| D-28 | Dashboard | Decided | Next.js (App Router) + TypeScript in `web/`. **No UI kit**: our own small components and CSS modules, charts as hand-written SVG. Reads the admin API only. Wireframes: [`wireframes.md`](wireframes.md). | M5 |

### Engineering

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-29 | "Own framework" rule | Decided | Prefer the standard library and our own small code over frameworks. **Go:** `net/http` (1.22+ routing), `log/slog`, `database/sql`-free `pgx/v5`, `go-ethereum` only for crypto/ABI/RPC, our own migration runner (embedded SQL). No web framework, no ORM, no DI container. **Python:** stdlib + `httpx` (+ optional `anthropic` for LLM mode); no LangChain/agent frameworks. **Web:** Next.js only. Dev/test tools are allowed without a row: `golangci-lint`, `pytest`, `ruff`, ESLint, `vitest`, k6, Terraform, the Prometheus client and the OpenTelemetry SDK (M6). Any other new dependency needs a line in this table. | M0 |
| D-30 | Code style: 70 % OOP / 30 % functional | Decided | **OOP (~70 %):** services, repositories, clients and handlers are structs with methods, built by constructors, depending on small interfaces (constructor injection). **Functional (~30 %):** domain rules are pure functions over values: money math, x402 encode/decode, state transitions, policy evaluation, ledger posting builders, HMAC signing. Pure code has no I/O, no clock (time is passed in), and table-driven tests. Details: [`coding-standards.md`](coding-standards.md). Exception to "interfaces at the consumer": `facilitator.Facilitator` and `signer.Signer` live with their implementations because several packages consume them. | M0 |
| D-31 | Database | Decided | PostgreSQL 16. Every money-moving write happens inside one `store.WithTx` call. Isolation: `READ COMMITTED` plus conditional updates and row locks; `SERIALIZABLE` is not needed with D-12. | M2 |
| D-32 | Time | Decided | Code that needs time takes a `clock.Clock` (interface with `Now()`); tests use a fake. Pure functions take `now time.Time` as a parameter. | M1 |
| D-33 | Errors and API | Decided | REST + JSON, `application/problem+json` (RFC 9457) errors with a stable `code` (`insufficient_budget`, `policy_denied`, `idempotency_conflict`, …). Wire money as decimal strings of atomic units. | M1 |
| D-34 | Observability | Decided | `slog` JSON logs with `payment_id`, `agent_id`, `trace_id`. Prometheus `/metrics`. OpenTelemetry tracing added in M6, viewed in Grafana Tempo via compose. | M1 / M6 |
| D-35 | Testing | Decided | Unit tests for pure code; integration tests against real Postgres (compose); fault tests with `mockfacilitator` (timeouts, settle-then-crash, 5xx); concurrency test for D-12; k6 load test in M6. Every safety check gets a planted failure to prove it can fail. Details: [`testing.md`](testing.md). | M1+ |
| D-36 | Local run | Decided | `docker compose up` brings up Postgres, `agentpayd`, `demo-merchant`, `mockfacilitator`, the dashboard and (M6) Grafana. Real-chain mode is a config switch (`FACILITATOR=public`). | M0 |
| D-37 | CI | Decided | GitHub Actions: Go fmt/vet/lint/test (+race) with a Postgres service, Python lint/test, web lint/build. | M0 |
| D-38 | Cloud | Proposed | Optional in M6: Terraform for one ECS Fargate service + RDS Postgres + Secrets Manager. Not required for v1.0. | M6 |
| D-39 | Module path, versions | Decided | Go 1.26, module `github.com/bibekgupta3333/agentpay`. Python 3.12. Node 22. | M0 |
| D-40 | Git ownership | Decided | All commits authored and committed as `bibekgupta3333 <bibekgupta3333@gmail.com>`. No co-author trailers. Conventional Commits. | M0 |
| D-41 | License | Open | MIT or Apache-2.0. Decide before the repo is made public. | M0 |

## Repository layout

```text
agentpay/
├── cmd/
│   ├── agentpayd/          # the monolith: gateway + broker + admin API + workers
│   ├── demo-merchant/      # upstream "paid" APIs (market data, news, sentiment, report)
│   ├── mockfacilitator/    # x402 facilitator fake with scripted faults (D-04)
│   └── agentpay-mcp/       # MCP stdio server (D-27)
├── internal/
│   ├── money/              # Amount type (pure)                         D-08
│   ├── x402/               # wire types + base64/JSON codec (pure)       D-03
│   ├── evm/                # EIP-712, EIP-3009, authorizationState RPC   D-16, D-18
│   ├── facilitator/        # Facilitator interface + HTTP client         D-04
│   ├── signer/             # Signer interface + encrypted-key signer     D-21
│   ├── agent/              # agents, API keys, budgets                   D-11, D-12, D-20
│   ├── catalog/            # marketplace services                        D-24
│   ├── policy/             # rules (pure) + engine                       D-22
│   ├── payment/            # state machine (pure) + buyer orchestrator   D-13..D-17
│   ├── gateway/            # seller-side x402 reverse proxy              D-02, D-05
│   ├── ledger/             # double-entry journal                        D-09, D-10
│   ├── idempotency/        # key store                                   D-15
│   ├── reconcile/          # UNKNOWN resolver + daily report             D-18
│   ├── outbox/             # outbox + webhook dispatcher                 D-25, D-26
│   ├── httpapi/            # REST handlers, middleware, problem+json     D-33
│   ├── store/              # pgx pool, WithTx, migrations                D-31
│   ├── clock/              # Clock interface                             D-32
│   └── config/
├── migrations/             # numbered SQL files, embedded
├── agent/                  # Python: agentpay client + research agent demo
├── web/                    # Next.js dashboard                           D-28
├── deploy/                 # docker-compose.yml, grafana, terraform (M6)
├── test/                   # integration, faults, concurrency, k6
└── docs/
```

## Related documents

[`investigation.md`](investigation.md) · [`architecture.md`](architecture.md) · [`system-design.md`](system-design.md) ·
[`api-design.md`](api-design.md) · [`data-model.md`](data-model.md) · [`x402-protocol.md`](x402-protocol.md) ·
[`coding-standards.md`](coding-standards.md) · [`testing.md`](testing.md) · [`wireframes.md`](wireframes.md) ·
[`implementation-roadmap.md`](implementation-roadmap.md)
