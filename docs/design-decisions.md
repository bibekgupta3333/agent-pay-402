# Design Decisions

AgentPay is a **learning and portfolio project**: payment infrastructure that lets autonomous AI agents buy access to
paid APIs over the x402 V2 protocol, inside budgets and spending policies, with a ledger that always balances. It runs
on testnet only (USDC on Base Sepolia). **Simple beats clever.** The interesting work is the engineering around the
payment (budget races, duplicate protection, crash recovery, accounting), not the number of services. Infrastructure
(Redis, NATS JetStream, EKS on AWS via Helm and Argo CD) is real but sized to the **minimum that works**: one small node, one replica
each, nothing that costs money while idle unless a demo is running.

Every other document builds on this one. Each decision has an ID (`D-xx`) that the other docs and code comments cite.
**Decided** means settled. **Proposed** means it is the default unless someone objects. **Open** means it must be
answered before the listed milestone. To change a decision: edit its row, log it in `CHANGELOG.md`, and update the
docs that cite it. IDs are never reused.

## Milestones

| # | Milestone | Rough size |
|---|-----------|------------|
| M0 | Repo setup, tooling, skeleton, local stack (Postgres, Redis, NATS) | 0.5 week |
| M1 | Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API | 1 week |
| M2 | Financial core: ledger, payment state machine, idempotency, atomic budget reservation, crash recovery | 1 week |
| M3 | Guardrails: simple policy (per-purchase max, daily limit), Redis rate limit, reconciliation | 0.5 week |
| M4 | Events: transactional outbox → NATS JetStream → reconcile-trigger and stats consumers | 0.5 week |
| M5 | Dashboard and demo: 3 operator screens + the Demo screen and scripted scenarios | 1 week |
| M6 | Kubernetes on AWS: Helm charts, OCI chart store, kind rehearsal, minimal EKS via Terraform, Argo CD GitOps | 1.5 weeks |
| M7 | Demo day and v1.0: end-to-end demo on EKS, failure scenarios shown live, README walkthrough | 0.5 week |

Task-level breakdown: [`../WBS.md`](../WBS.md). Goals, exit criteria and schedule: [`implementation-roadmap.md`](implementation-roadmap.md).

## Decisions

### Scope and shape

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-01 | Architecture | Decided | **One Go modular monolith** (`agentpayd`) with packages per module, built as **one image** that runs in one of three modes: `api` (buyer broker + admin API), `gateway` (seller proxy), `worker` (outbox relay, NATS consumers, reconciler, restart sweep). Each mode is its own Kubernetes Deployment so it can scale and fail independently; locally `agentpayd all` runs every mode in one process. `agentpayd migrate` is a one-shot subcommand, not a mode (D-44). No microservices: modes share the code, the schema and the release. | M0 |
| D-02 | Two roles in one binary | Decided | **Seller side:** an x402 reverse proxy (`internal/gateway`) in front of registered upstream APIs. **Buyer side:** a payment broker (`internal/payment`) that agents call to buy a resource; it handles the 402, policy, budget, signing, retry and ledger. The two sides share no state except the catalog. | M1 |
| D-03 | Protocol | Decided | **x402 V2** over HTTP: `PAYMENT-REQUIRED`, `PAYMENT-SIGNATURE`, `PAYMENT-RESPONSE` headers. Scheme `exact`, network `eip155:84532` (Base Sepolia), asset USDC. No proprietary 402 format. Wire details: [`x402-protocol.md`](x402-protocol.md). | M1 |
| D-04 | Facilitator | Decided | Verification and settlement go through a facilitator (`/verify`, `/settle`, `/supported`) behind a `Facilitator` interface. Two implementations: the public testnet facilitator, and our own `cmd/mockfacilitator` (no chain, scripted faults) for tests and failure injection. The mock also serves a **fake chain view** — a tiny JSON-RPC subset (`eth_call` for USDC `authorizationState`, `eth_getTransactionReceipt`, `eth_getBlockByNumber`) backed by its own record of settled authorizations — so the reconciler (D-18) runs unchanged against it. Exact public URL is validated in M1. | M1 |
| D-05 | Settlement ordering (seller) | Decided | Gateway order: decode → `verify` → forward to upstream → if upstream succeeds, `settle` → return response with `PAYMENT-RESPONSE`. Upstream failure means no settle (the buyer is not charged). If settle fails after the upstream succeeded, the gateway **withholds the upstream body** and returns `402` with a failed `PAYMENT-RESPONSE`; the seller absorbs that one call's cost. Rule G-1: every response produced after `/settle` was called carries `PAYMENT-RESPONSE`. | M1 |
| D-06 | Network and funds | Decided | **Testnet only.** No mainnet config path exists. Faucet USDC only. | M0 |
| D-07 | Simplicity guardrails | Decided | **Not in v1:** Kafka, service mesh, Karpenter, Argo CD Image Updater, Argo Rollouts, ApplicationSets, Argo CD HA/SSO, NAT gateways, multi-AZ HA, multi-region, autoscaling beyond `max 2` nodes, dynamic pricing, `upto` scheme, webhooks, MCP server, human approvals, marketplace admin, k6 load tests, OpenTelemetry tracing (all post-1.0), refunds, fiat, KYC, multi-tenant auth, mainnet. Redis, a message queue and Kubernetes are **in** (D-42..D-48, changed 2026-11-28) but each has one job and a minimal footprint. | — |

### Money and accounting

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-08 | Money type | Decided | `money.Amount` = **int64 atomic USDC units** (6 decimals, `1 USDC = 1_000_000`). No floats anywhere in Go, SQL (`BIGINT`), JSON (decimal **string** on the wire), or the dashboard. Parsing/formatting are pure functions. | M1 |
| D-09 | Ledger | Decided | **Double-entry**, append-only `journal_entries` + `postings`. Every entry's postings sum to zero (checked in Go before insert and by a deferred SQL constraint trigger). Rows are never updated or deleted; corrections are reversing entries. | M2 |
| D-10 | Accounts | Decided | Per agent: `agent:{id}:available`, `agent:{id}:reserved`, `agent:{id}:spent`. Shared: `treasury` (funding source), `merchant:{id}:revenue` (seller side). Seller side: `chain:inbound` (counter-account) → `merchant:{id}:revenue`. Movements: fund (treasury→available), reserve (available→reserved), settle (reserved→spent), release (reserved→available). | M2 |
| D-11 | Budget counters | Decided | `budgets` row per agent (`limit`, `reserved`, `spent`) is the fast path. `limit` (column `limit_amount`, since `limit` is reserved in SQL) = **total funded**; funding raises it, so `limit - reserved - spent` is the available balance. The row and is updated **in the same DB transaction** as the ledger entry. An invariant test and a `make audit` check prove counters equal ledger balances. A CHECK `reserved + spent <= limit` backs D-12; lowering a limit below current usage is therefore rejected (by design). | M2 |
| D-12 | Atomic reservation | Decided | One conditional statement: `UPDATE budgets SET reserved = reserved + $amt WHERE agent_id = $id AND limit - spent - reserved >= $amt`. Zero rows ⇒ insufficient budget. No application locks, and **never Redis**: money correctness lives only in Postgres (D-42). Target: **zero overspend** under 1,000 concurrent requests. | M2 |

### Payments

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-13 | Payment state machine | Decided | States: `CREATED → APPROVED \| DENIED` (events `policy_allow`, `policy_deny`), `APPROVED → RESERVED`, `RESERVED → SIGNED`, `SIGNED → SUBMITTED`, `SUBMITTED → SETTLED \| FAILED \| UNKNOWN`, `UNKNOWN → SETTLED \| FAILED` (reconciler only). `APPROVED` and `RESERVED` commit in **one transaction**; if the D-12 reservation fails, that rolls back and the payment goes `CREATED → DENIED` (`insufficient_budget`). `RESERVED \| SIGNED → FAILED` (`abandon`, releases the reservation) is used by the restart sweep when the authorization window is too short to finish (`validBefore − now < 30 s`: 20 s seller timeout plus margin); this is safe because `SUBMITTED` is durable before anything leaves the process (D-14). Terminal: `DENIED`, `SETTLED`, `FAILED`. The transition table is a **pure function** `Next(state, event) (state, error)`; illegal transitions are errors, never silently ignored. | M2 |
| D-14 | Persist before acting | Decided | Each transition is committed **before** the side effect it enables (sign, submit). A crash therefore leaves a payment in a known state that a restart or the reconciler can resume. `SUBMITTED` is written before the HTTP call to the seller. | M2 |
| D-15 | Idempotency | Decided | Agents send `Idempotency-Key` (required on `POST /v1/purchases`). Stored with a SHA-256 of the request body. Same key + same body ⇒ same payment and same response (replayed). Same key + different body ⇒ `409 idempotency_conflict`. Same key while the first request is still running ⇒ `409 request_in_progress` + `Retry-After`. Keys kept 7 days. | M2 |
| D-16 | Nonce = idempotency at the chain | Decided | The EIP-3009 nonce is **random 32 bytes generated once per payment and stored** before signing. Every retry of that payment reuses the same signed authorization, so the USDC contract itself rejects a second transfer. A new nonce is only created for a new payment. | M2 |
| D-17 | Unknown outcomes | Decided | Timeout or crash after `SUBMITTED` ⇒ `UNKNOWN`. The budget stays **reserved** (never released on a guess). A settle failure reported by the seller (`PAYMENT-RESPONSE` with `success: false`) also goes to `UNKNOWN`, because the transfer may still land. An `UNKNOWN` payment blocks a new payment for the same idempotency key. On restart, a sweep resumes `RESERVED`/`SIGNED` payments (or abandons them, D-13); a `SUBMITTED` payment is never re-sent blindly — it becomes `UNKNOWN`. | M2 |
| D-18 | Reconciliation | Decided | A reconciler goroutine polls `UNKNOWN` payments and calls USDC `authorizationState(payer, nonce)` on Base Sepolia. Used ⇒ confirm with the `AuthorizationUsed` event / stored tx hash receipt (a *canceled* nonce also reads `true`), then `SETTLED`. Store the tx hash from every settle response, even `settlement_pending` (public RPC limits `eth_getLogs` to 200 blocks). Expiry is judged by block timestamp, not our clock. Unused **and** `validBefore` passed ⇒ `FAILED` + release. Unused and still valid ⇒ check again later. Also a daily report comparing settled payments with on-chain transfers. | M3 |
| D-19 | Authorization window | Decided | `validBefore = now + min(120 s, maxTimeoutSeconds)`. Short windows bound how long settlement can remain in flight. Store `validAfter`, `validBefore`, and the nonce together before signing. The worker requires at least 30 seconds left to submit. | M2 |

### Agents, keys and policy

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-20 | Agent identity | Decided | An agent is a row with an ID, name, status (`active`, `paused`) and an API key (stored as SHA-256 hash, shown once). Agents authenticate with `Authorization: Bearer <key>`. The operator console uses a single admin token from config (localhost sandbox). | M1 |
| D-21 | Wallets and signing | Decided | Each agent has its own testnet EOA. Private keys live behind a `Signer` interface. v1: AES-GCM-encrypted keys in Postgres with the master key from env (sandbox custodial, testnet only). AWS KMS signer is a post-1.0 option behind the same interface. Agents never see private keys; this is what lets the policy engine sit in the signing path. **Signing allowlist:** the signer refuses unless network = `eip155:84532`, asset = Base Sepolia USDC, and EIP-712 domain = `name "USDC"`, `version "2"` (not "USD Coin"). | M1 |
| D-22 | Policy engine | Decided | Policies are **data** (JSON per agent) evaluated by **pure functions**, two rules only: **per-purchase max** and **daily limit** (plus the agent's `active/paused` status). `Evaluate(policy, request, usage) Decision` returns allow/deny with a reason code. A "day" is the UTC calendar day. The daily limit is **soft** under concurrency (usage is read before reserving); only the D-12 total budget is a hard guarantee. Allowlists and approval thresholds were removed 2026-11-29 (see D-23). | M3 |
| D-23 | Human approval | **Removed** | Removed 2026-11-29 (learning scope: another state flow, little new learning). No `needs_approval`, no operator approve/deny. | — |
| D-24 | Service catalog | Decided | `services` table **seeded by a migration** with the five demo APIs (market data $0.05, fundamentals $0.10, news $0.02, sentiment $0.15, premium report $0.80): name, upstream URL, gateway path, price (`money.Amount`), `payTo`, network, asset. Read-only API `GET /v1/services`; no marketplace admin. Prices are fixed per call. The broker probes the seller for its 402 **before** creating the payment; if the seller's requirements don't match the catalog (price, payTo, network, asset) the purchase fails with `price_mismatch`. | M1 |

### Events, tools, UI

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-25 | Events | Decided | **Transactional outbox → NATS JetStream:** domain events (`payment.settled`, `payment.failed`, `payment.denied`, `payment.unknown`) are inserted in the same transaction as the state change. The worker's relay **claims** unpublished rows with `FOR UPDATE SKIP LOCKED` by setting a short lease (`claimed_until`) and commits, **publishes outside any transaction** to JetStream (D-43) with `Nats-Msg-Id = event_id`, then marks them published in a second short transaction. No network I/O happens while row locks are held; an expired lease lets another relay retry, and the duplicate window plus consumer idempotency absorb a double publish. The outbox stays because a publish can't be atomic with a Postgres commit. | M4 |
| D-26 | Webhooks | **Removed** | Removed 2026-11-29: NATS consumers already teach event delivery. | — |
| D-27 | MCP server | **Removed** | Removed 2026-11-29: a separate topic; candidate for after v1.0. | — |
| D-28 | Dashboard | Decided | Next.js (App Router) + TypeScript in `apps/web/`. **No UI kit**: our own small components and CSS modules, charts as hand-written SVG. **Four screens:** Overview, Agents (with budget top-up and pause), Transactions + Payment detail (state timeline, x402 details, ledger lines), and **Demo** (D-51). Reads the admin API only. Wireframes: [`wireframes.md`](wireframes.md). | M5 |

### Engineering

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-29 | "Own framework" rule | Decided | Prefer the standard library and our own small code over frameworks. **Go:** **Gin** (`github.com/gin-gonic/gin`) for HTTP routing, middleware and binding in every Go server (`agentpayd` api/gateway, `demo-merchant`, `mockfacilitator`; changed 2026-11-29 from `net/http` routing; the gateway still proxies with `net/http/httputil.ReverseProxy` inside a Gin handler), `log/slog` (Gin's default logger is replaced by slog middleware), `database/sql`-free `pgx/v5`, `go-ethereum` only for crypto/ABI/RPC, our own migration runner (embedded SQL). Gin is the only web framework; no ORM, no DI container, handlers stay thin and call services. **Python:** stdlib + `httpx` (+ optional `anthropic` for LLM mode); no LangChain/agent frameworks. **Web:** Next.js only. Infra clients allowed: `github.com/redis/go-redis/v9` (D-42) and `github.com/nats-io/nats.go` (D-43). Dev/test tools are allowed without a row: `golangci-lint`, `pytest`, `ruff`, ESLint, `vitest`, Terraform, Helm, kind, `kubeconform`, `oras` (Artifact Hub metadata, D-45), the Prometheus client. Any other new dependency needs a line in this table. | M0 |
| D-30 | Code style: 70 % OOP / 30 % functional | Decided | **OOP (~70 %):** services, repositories, clients and handlers are structs with methods, built by constructors, depending on small interfaces (constructor injection). **Functional (~30 %):** domain rules are pure functions over values: money math, x402 encode/decode, state transitions, policy evaluation, ledger posting builders, HMAC signing. Pure code has no I/O, no clock (time is passed in), and table-driven tests. Details: [`coding-standards.md`](coding-standards.md). Exception to "interfaces at the consumer": `facilitator.Facilitator` and `signer.Signer` live with their implementations because several packages consume them. | M0 |
| D-31 | Database | Decided | PostgreSQL 16. Every money-moving write happens inside one `store.WithTx` call. Isolation: `READ COMMITTED` plus conditional updates and row locks; `SERIALIZABLE` is not needed with D-12. | M2 |
| D-32 | Time | Decided | Code that needs time takes a `clock.Clock` (interface with `Now()`); tests use a fake. Pure functions take `now time.Time` as a parameter. | M1 |
| D-33 | Errors and API | Decided | REST + JSON, `application/problem+json` (RFC 9457) errors with a stable `code` (`insufficient_budget`, `policy_denied`, `idempotency_conflict`, …). Wire money as decimal strings of atomic units. | M1 |
| D-34 | Observability | Decided | `slog` JSON logs with `payment_id`, `agent_id`, `request_id`, and Prometheus `/metrics`. That's all for v1: OpenTelemetry tracing, Grafana and Tempo are **post-1.0** (removed 2026-11-29). | M1 |
| D-35 | Testing | Decided | Unit tests for pure code; integration tests against real Postgres, Redis and NATS (compose); dependency-outage tests (Redis down ⇒ purchases still work; NATS down ⇒ outbox backs up and drains with no lost or duplicated event); `helm lint` + `kubeconform` + a kind smoke test; fault tests with `mockfacilitator` (timeouts, settle-then-crash, 5xx); concurrency test for D-12; the four demo scenarios (D-51) double as an end-to-end smoke test. Every safety check gets a planted failure to prove it can fail. Details: [`testing.md`](testing.md). | M1+ |
| D-36 | Local run | Decided | Inner loop: `docker compose up` brings up Postgres, Redis, NATS, `agentpayd all`, `demo-merchant`, `mockfacilitator`, the dashboard (M0 ships Postgres, Redis and NATS on host ports 15432, 16379, 14222/18222; M1 adds a one-shot `migrate`, `agentpayd all` on host ports 18080 (api) and 18081 (gateway) and `demo-merchant` on 19001, with `mockfacilitator` joining once it serves HTTP; the dashboard comes in M5). Cluster loop: `make kind-up` installs the same Helm chart on kind (D-44). Real-chain mode is a config switch (`FACILITATOR=public`). | M0 |
| D-37 | CI | Decided | GitHub Actions: Go fmt/vet/lint/test (+race) with Postgres, Redis and NATS services, Python lint/test, web lint/build, `helm lint` + `kubeconform` for both charts and the Argo CD manifests (M6). On a tag: build multi-arch (amd64 + arm64) images, package and push both charts to the OCI store (D-45), then **open a PR** (with a GitHub App installation token, because PRs opened with `GITHUB_TOKEN` don't trigger CI) that bumps `targetRevision`/image tags in `infra/gitops/` — merging it is the deploy (D-50). Nightly: kind smoke test. CI never talks to AWS or the cluster. | M0 / M6 |
| D-38 | Cloud | Decided | **Superseded by D-46** (EKS instead of ECS Fargate, 2026-11-28). | — |
| D-39 | Module path, versions | Decided | Go 1.26, modules `github.com/bibekgupta3333/agent-pay-402/apps/backend` and `github.com/bibekgupta3333/agent-pay-402/test` (match the GitHub repo `bibekgupta3333/agent-pay-402`). Python 3.12. Node 22. | M0 |
| D-40 | Git ownership | Decided | All commits authored and committed as `bibekgupta3333 <bibekgupta3333@gmail.com>`. No co-author trailers. Conventional Commits; commit messages and PR titles never contain WBS IDs (the WBS links to PRs, not the other way round). Large changes are split into logical commits that each build and pass tests, and PRs are merged by **fast-forwarding `main` from the command line** (GitHub's squash/rebase buttons rewrite commits and make GitHub the committer); bot PRs are reapplied as owner commits (changed 2026-11-29). M0 commits on `main` (squash-merged) show GitHub as committer; the author is still the owner. | M0 |
| D-41 | License | Decided | Apache-2.0 (same as the raftkv reference project; the repo is public). | M0 |

### Infrastructure (added 2026-11-28)

| ID | Topic | Status | Decision | Milestone |
|----|-------|--------|----------|-----------|
| D-42 | Redis | Decided | Redis 7, **one replica, no persistence, no cluster mode** — a cache, never a source of truth. Jobs: (1) per-agent rate limiting (token bucket in one Lua script) → `429 rate_limited`; (2) catalog cache (`GET /v1/services`, 60 s TTL; the catalog only changes by migration, so TTL is enough); (3) dashboard stats cache (30 s TTL). **Never** budgets, idempotency or payment state (those stay in Postgres, D-12, D-15). Redis down ⇒ rate limiting fails **open** (logged + metric; the budget still caps spend) and caches fall through to Postgres. Interface `ratelimit.Limiter` / `cache.Cache` so tests use in-memory fakes. | M3 |
| D-43 | Message queue | Decided | **NATS JetStream** runs as one server with file storage (1 GiB PVC on Kubernetes). The worker provisions `AGENTPAY_EVENTS` with subjects `agentpay.events.>`, 7-day / 512 MiB limits and a 2-minute duplicate window. Three durable pull consumers use explicit acknowledgement and at most eight deliveries: `reconcile-trigger` schedules `payment.unknown` for reconciliation with polling as a backstop, `stats` refreshes dashboard aggregates and feeds Demo, and `audit-sink` records outcomes. A separate durable consumer records delivery-exhaustion advisories. Domain effects dedupe by `event_id`. The payment path never waits on NATS. | M4 |
| D-44 | Kubernetes packaging | Decided | **Two Helm charts:** `infra/helm/agentpay-platform` provides a Postgres StatefulSet and backup CronJob, Redis, and the official `nats` chart pinned in `Chart.lock`. `infra/helm/agentpay` provides API, gateway, worker, web, merchant and optional mock facilitator. Install the platform first. The app migrate Job has Helm pre-install/pre-upgrade and explicit Argo CD PreSync annotations. Backend readiness requires the database schema to be at or above the binary version. Migrations are forward-only and backward compatible (expand/contract). Each chart has default, kind and EKS values with a schema. Workloads use resource requests/limits and non-root security contexts. Long-running services have probes. | M6 |
| D-45 | Chart and image store | Decided | **OCI on GHCR:** publish four multi-arch images at `ghcr.io/bibekgupta3333/agentpay-*` and both charts at `oci://ghcr.io/bibekgupta3333/charts/{agentpay-platform,agentpay}` with the exact Git tag version (without the `v`). The tag workflow verifies anonymous access before proposing the kind and EKS chart and app image pins. First public publication and the automated bump PR are pending. Artifact Hub listings and publisher verification are pending. | M6 |
| D-46 | AWS / EKS, minimum resources | Decided | **Personal AWS account only.** `make eks-up` requires the `agentpay` profile, rejects other profile names, clears ambient credential variables, and compares STS to `AGENTPAY_AWS_ACCOUNT_ID`. The AWS providers in both Terraform roots and the configured S3 backend restrict the allowed account. `bootstrap` owns the protected versioned SSE-KMS state bucket, KMS key and budget (default USD 30/month). `eks` uses native S3 locking and provisions Kubernetes 1.35 by default, one ARM64 `t4g.medium` Spot group (min/desired/max 1/1/2) in one AZ, two public subnets without NAT, VPC CNI prefix delegation, and VPC CNI and EBS CSI IRSA roles. Use port-forwards. A chart Ingress requires a separately supplied controller. First personal apply and teardown are pending. `make eks-down` is unimplemented. CI holds no AWS credentials. | M6 |
| D-47 | Postgres on EKS | Decided | Default: single-pod Postgres 16 StatefulSet with a 5 GiB encrypted gp3 PVC on EKS. The nightly CronJob keeps seven dumps in `backups/` on that PVC. The node group uses one AZ for zonal volume reattachment. `postgres.external.enabled=true` omits bundled Postgres and its CronJob. An external database such as RDS and its `DATABASE_URL` must be supplied separately. | M6 |
| D-48 | Secrets on Kubernetes | Decided | Create four SSM SecureStrings out of band under `/agentpay/eks/`: `POSTGRES_PASSWORD`, `DATABASE_URL`, `AGENTPAY_ADMIN_TOKEN` and `AGENTPAY_MASTER_KEY`. The EKS root reads them and creates `agentpay-secrets`. The charts reference its keys. Decrypted values are present in protected Terraform state. For local kind, `make k8s-secrets` creates the same Secret from `.env.k8s`. KMS signing for wallets stays post-1.0 (D-21). | M6 |
| D-49 | Worker and pod lifecycle | Decided | The `worker` Deployment uses one replica with `Recreate` and exposes probes and metrics on port 8082. Work coordination uses claim leases, conditional updates and consumer deduplication. A process-wide worker advisory lock and a dedicated relay flush phase are unimplemented. Helm uses a 32 s pod grace period. On SIGTERM the HTTP servers fail readiness and drain while background loops cancel. Unacknowledged messages can be redelivered and unfinished claims can be reclaimed after lease expiry. For a lost JetStream volume, `agentpayd relay --republish-since <RFC3339>` replays retained published outbox rows with their original IDs. | M6 |
| D-50 | GitOps with Argo CD | Decided | Terraform owns the EKS infrastructure, namespace and Secret, and bootstraps Argo CD and the root Application (`kubectl_manifest`). The official chart defaults to `10.20.0` and runs one controller, repo server, server and Redis. Dex and notifications are disabled, and ApplicationSet has zero replicas. The server exposes a ClusterIP Service for local HTTP port-forwarding. The root manages platform (wave 0) and app (wave 1) children with exact OCI chart pins and Git values sources, automated prune and self-heal, and server-side apply. Child health accounts for sync status, chart revision and hook completion. Platform claim templates carry `Prune=false`. Merging the bump PR deploys the pins and reverting it rolls them back. Both charts use PostSync smoke Jobs. OCI-backed kind Argo CD and personal deployment and teardown are pending. Teardown is manual: cascade the root, verify PVC and volume removal, then destroy only the `eks` root. | M6 |
| D-51 | Demo | Decided | A built-in, sandbox-only **demo runner** (`internal/demo`, enabled only when `DEMO_MODE=true`; the flag does not exist outside sandbox config) drives the **real** purchase API with a dedicated demo agent, so every demo step exercises the same code as production paths. Scenarios, each a pure script of steps plus expected outcomes: (1) **research-agent** — $1.00 budget buys market data, news, sentiment ($0.22), the $0.80 premium report is denied by the per-purchase max; (2) **duplicate-retry** — the same `Idempotency-Key` sent 5×, exactly one charge; (3) **concurrent-burst** — 50 parallel $0.05 purchases on a $0.20 budget, exactly 4 settle, zero overspend; (4) **settlement-timeout** — the mock facilitator drops the settle response, the payment goes `UNKNOWN` and the reconciler resolves it. Admin endpoints `POST /v1/admin/demo/reset` (fresh demo agent + budget) and `POST /v1/admin/demo/scenarios/{name}`; the Demo screen shows the live payment feed, the budget bar and a pass/fail check per expected outcome. `make demo` runs all four from the CLI and exits non-zero on any failed check (also a CI smoke test). The Python research agent stays as the "real AI agent" demo. **Demo agent:** policy per-purchase max $0.50, daily limit $5.00; its rate limit is raised (burst 100) so concurrent-burst tests the budget, not the limiter. **Reset** never edits the append-only ledger: it pauses the current demo agent and creates a fresh `demo-<n>` agent funded by a normal `fund` entry. Results are returned, not stored. On EKS the demo runs against the mock facilitator; a real Base Sepolia payment is shown locally (`FACILITATOR=public`). | M5 |
| D-52 | Repository layout | Decided | Monorepo: `apps/backend` (Go module), `apps/agent` (Python), `apps/web` (Next.js); top-level `infra/` (compose, Helm, GitOps, Terraform), `test/` (black-box e2e/fault/load against a running stack), `docs/`. One root `Makefile`; CI workflows use path filters so each app builds only when it changes. See the layout below. | M0 |

## Repository layout

Decided 2026-11-29 (D-52): a **monorepo** with the three runnable apps under `apps/` and everything shared or
cross-cutting at the top level. Go paths in the docs (`cmd/…`, `internal/…`, `migrations/`) are relative to
`apps/backend`, which holds the Go module.

```text
agent-pay-402/
├── apps/
│   ├── backend/                # Go module …/agent-pay-402/apps/backend (D-39)
│   │   ├── cmd/
│   │   │   ├── agentpayd/      # the monolith: api | gateway | worker | all | migrate (D-01); wiring only
│   │   │   ├── demo-merchant/  # the five "paid" demo APIs
│   │   │   └── mockfacilitator/ # facilitator fake + fake chain view (D-04)
│   │   ├── internal/
│   │   │   ├── money/  clock/  config/  version/        # basics (pure money, D-08, D-32); build version stamp
│   │   │   ├── app/                                     # run modes, servers, worker loop, D-49 shutdown, D-44 schema readiness
│   │   │   ├── x402/  evm/  signer/  facilitator/       # protocol + crypto (D-03, D-04, D-16, D-21)
│   │   │   ├── agent/  catalog/  policy/                # agents + budgets, seeded catalog, two-rule policy
│   │   │   ├── payment/  idempotency/  ledger/          # state machine, D-15, double-entry (D-09..D-17)
│   │   │   ├── gateway/                                 # seller-side x402 proxy (D-02, D-05)
│   │   │   ├── reconcile/                               # UNKNOWN resolver + restart sweep (D-18)
│   │   │   ├── outbox/  events/                         # outbox relay → NATS JetStream (D-25, D-43)
│   │   │   ├── ratelimit/  cache/                       # Redis, never money (D-42)
│   │   │   ├── demo/                                    # sandbox demo runner (D-51)
│   │   │   └── httpapi/  store/                         # REST handlers, pgx + WithTx + migrator
│   │   ├── migrations/         # numbered SQL (NNNN_name.sql) + embed.go (`migrations.FS`) + README.md
│   │   ├── Dockerfile          # multi-arch; `--build-arg CMD=agentpayd|demo-merchant|mockfacilitator` (dev version M1, hardened M6)
│   │   ├── .golangci.yml       # lint + formatter config (forbidigo `time.Now` rule, D-32)
│   │   └── go.mod  go.sum      # golangci-lint pinned via the `tool` directive
│   ├── agent/                  # Python 3.12: AgentPay client + research agent (pyproject.toml, tests/); .gitkeep until M1
│   └── web/                    # Next.js dashboard (D-28); .gitkeep until M5
├── infra/                      # helm/, gitops/, terraform/ are .gitkeep placeholders until M6
│   ├── compose/                # docker-compose.yml (local, D-36) + .env.example (public local-dev values)
│   ├── helm/
│   │   ├── agentpay-platform/  # Postgres, Redis, NATS dep, pg_dump (D-44)
│   │   └── agentpay/           # app modes, web, demo merchant, migrate hook (D-44)
│   ├── gitops/{kind,eks}/      # Argo CD root app + Applications (D-50)
│   └── terraform/
│       ├── bootstrap/          # state bucket, Budgets alarm (kept, D-46)
│       └── eks/                # EKS, node group, Argo CD bootstrap, secrets (D-46, D-48)
├── test/                       # Go module …/agent-pay-402/test: black-box tests against a running stack
│   │                           # (today only doc.go + go.mod; the subdirectories below arrive with their milestones)
│   ├── e2e/                    # demo scenarios + purchase flows over HTTP
│   ├── concurrency/            # D-12 / D-15 races over HTTP, checked with SQL
│   ├── outage/                 # Redis / NATS stopped mid-test
│   ├── faults/                 # mockfacilitator faults, process kill at crash points
│   └── k8s/                    # kind + Argo CD checks
├── go.work  go.work.sum        # ties apps/backend and test together
├── docs/                       # design docs, wireframes, demo script
├── .github/
│   ├── workflows/              # pr.yml today (per-app path filters); nightly + release later (D-37)
│   └── pull_request_template.md
├── Makefile                    # one entry point for every app and infra task
├── .editorconfig  .gitignore  LICENSE (Apache-2.0, D-41)
└── Agent.md  CLAUDE.md  README.md  CONTRIBUTING.md  WBS.md  CHANGELOG.md  memory.md
```

Unit and integration tests that need Go `internal/` packages stay next to the code in `apps/backend` (Go can't
import `internal/` from another module). `test/` is its own small Go module joined by `go.work`; it only talks to a
running stack (HTTP, SQL, Docker/kubectl), which is exactly what fault and outage tests need.

## Related documents

[`investigation.md`](investigation.md) · [`architecture.md`](architecture.md) · [`system-design.md`](system-design.md) ·
[`api-design.md`](api-design.md) · [`data-model.md`](data-model.md) · [`x402-protocol.md`](x402-protocol.md) ·
[`coding-standards.md`](coding-standards.md) · [`testing.md`](testing.md) · [`wireframes.md`](wireframes.md) ·
[`deployment.md`](deployment.md) · [`implementation-roadmap.md`](implementation-roadmap.md)
