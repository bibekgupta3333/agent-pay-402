# AgentPay Work Breakdown Structure (WBS)

This is the task-level plan for [docs/implementation-roadmap.md](docs/implementation-roadmap.md). Decisions are cited
by ID from [docs/design-decisions.md](docs/design-decisions.md), which is binding. AgentPay is a learning and portfolio
project: one Go monolith (`agentpayd`, D-01) run as `api`, `gateway` and `worker` modes, a Python agent, a Next.js
dashboard, Postgres, Redis (D-42) and NATS JetStream (D-43), packaged as two Helm charts (D-44) for kind and a minimal
EKS cluster on a real AWS account (D-46), deployed by Argo CD from git (D-50), on Base Sepolia testnet only (D-06).
The plan is about seven and a half weeks for one person. Every task aims
at a working, tested feature. Anything in D-07's "not in v1" list is out of scope, however small it looks.

Related: [architecture.md](docs/architecture.md), [system-design.md](docs/system-design.md),
[api-design.md](docs/api-design.md), [data-model.md](docs/data-model.md), [x402-protocol.md](docs/x402-protocol.md),
[wireframes.md](docs/wireframes.md), [testing.md](docs/testing.md), [deployment.md](docs/deployment.md).

> **Renumbering note (2026-11-28).** The scope change that added Redis, NATS JetStream and Kubernetes (D-42..D-48)
> split the old M6 into M6 (Kubernetes) and M7 (reliability and v1.0). The old section 6 is now section 7 and leaves
> were renumbered once. This was allowed only because no leaf had been ticked or referenced in a PR yet; from here on
> the "never renumber" rule below applies in full.
>
> **M6 rework (2026-11-28).** D-44 was revised to two charts and D-50 added Argo CD on a real AWS account, so section 6
> was rewritten and renumbered within itself (M6 grew to 1.5 weeks). Again allowed only because nothing in section 6
> had been ticked or referenced in a PR.

## How to use this file

- **Numbering follows the milestones.** Section `N` is milestone `MN` (section `0` = M0 … section `7` = M7). Leaves are
  numbered `N.x.y`. Never renumber an item once it has been ticked or referenced in a PR. Add new items at the end of a
  group (e.g. `2.4.6`).
- **Each leaf is a small, checkable piece of work** (a day or less; most are a few hours). The text after `→` says how
  to verify it. If a leaf turns out bigger, split it in the PR that starts it.
- **Tick the box in the same PR that does the work**, and append the PR number: `- [x] 2.2.4 ... (#17)`. A box ticked
  without a PR link (or a commit SHA for doc-only work) doesn't count.
- **Each milestone ends with an exit-review group.** It is ticked only when every exit criterion in the roadmap has a
  linked CI run, test name, `make` target output or committed artifact, `CHANGELOG.md` and `memory.md` are updated, and
  the milestone's version tag exists.
- **Each milestone has a docs-sync leaf.** Re-read the docs that milestone touched against the code and fix whichever
  is wrong. The lesson from raftkv: docs drift from the *plan*, not from the code, so a doc written before the code is
  wrong in small ways until someone re-reads it.
- **Update the progress table** below in the same PR (count ticked leaves per milestone). The `Leaves` column counts
  only leaf checkboxes (3-level items), not group headings.
- **Scope guard.** A new idea that is not needed for an exit criterion goes to `post-1.0` with a one-line reason, not
  into a milestone. Deferred items keep their number and are never deleted.

## Progress summary

| Milestone | Theme | Done / Leaves | Est. weeks | Status | Tag |
|-----------|-------|---------------|------------|--------|-----|
| M0 | Repo setup, tooling, skeleton, local stack | 0/17 | 0.5 | Not started | `v0.0.1` |
| M1 | Vertical slice: agent → gateway → 402 → USDC → facilitator → paid API | 0/24 | 1 | Not started | `v0.1.0` |
| M2 | Financial core: ledger, state machine, idempotency, atomic reservation | 0/28 | 1 | Not started | `v0.2.0` |
| M3 | Agentic platform: marketplace, policy, multi-agent, reconciliation, Redis | 0/24 | 1 | Not started | `v0.3.0` |
| M4 | Events and tools: outbox → NATS JetStream, webhooks, MCP server | 0/16 | 0.5 | Not started | `v0.4.0` |
| M5 | Dashboard: Next.js operator console and stats API | 0/20 | 1 | Not started | `v0.5.0` |
| M6 | Kubernetes on AWS: Helm charts, OCI store, kind rehearsal, EKS via Terraform, Argo CD | 0/33 | 1.5 | Not started | `v0.6.0` |
| M7 | Reliability and v1.0: faults, outages, k6, tracing, demo | 0/18 | 1 | Not started | `v1.0.0` |
| **Total** | | **0/180** | **7.5** | | |

---

## 0. M0 — Repo setup, tooling, skeleton, local stack

- [ ] **0.1 Repository skeleton**
  - [ ] 0.1.1 `go mod init github.com/bibekgupta3333/agentpay` with Go 1.26 (D-39) → `go build ./...` passes
  - [ ] 0.1.2 Directory layout from design-decisions.md (a `doc.go` per package) and stub mains for `agentpayd`, `demo-merchant`, `mockfacilitator`, `agentpay-mcp` with version stamped via `-ldflags` → `go vet ./...` passes, `agentpayd --version` prints version and git SHA
  - [ ] 0.1.3 README (pitch, testnet-only warning per D-06, doc links), CONTRIBUTING.md (Conventional Commits, author per D-40, WBS ticking rule), `.gitignore`, `.editorconfig`, PR template with a "WBS items ticked" checklist → render on GitHub
  - [ ] 0.1.4 `CHANGELOG.md` (Keep a Changelog, `Unreleased`) and `memory.md` (decisions, gotchas, how-tos) → files exist with headings
  - [ ] 0.1.5 Resolve D-41 (license) and add `LICENSE`; confirm D-29's dev-tool list covers everything M0 installs → design-decisions.md shows D-41 `Decided`, CHANGELOG entry
  - [ ] 0.1.6 `agentpayd` mode skeleton (D-01): `agentpayd api|gateway|worker|all|migrate`; `all` starts the api, gateway and worker loops in one process, `migrate` applies migrations and exits 0, an unknown mode exits 2 with usage; each mode shuts down cleanly on `SIGTERM` → `TestModeDispatch` table, `agentpayd all` serves `/livez` on both ports
- [ ] **0.2 Tooling**
  - [ ] 0.2.1 Makefile targets `help all fmt fmt-check lint test test-integration race build up down migrate audit clean` (`audit` is a stub until 2.7.1; `fuzz`, `faults`, `load`, `testnet-smoke`, `kind-up`, `kind-argocd`, `k8s-secrets`, `eks-up`, `eks-down` are added by the leaves that need them, testing.md §12) → `make help` lists each, `make all` (= `fmt-check lint test build`) passes
  - [ ] 0.2.2 `.golangci.yml` (govet, errcheck, staticcheck, gosec, forbidigo) with a `forbidigo` rule banning `time.Now` outside `internal/clock` and `cmd/` (D-30, D-32) → lint passes, a planted `time.Now()` in `internal/policy` fails
- [ ] **0.3 Local stack and database**
  - [ ] 0.3.1 `deploy/compose/docker-compose.yml` (D-36) with `postgres:16` (healthcheck, named volume), `redis:7` (no persistence: `--save "" --appendonly no`) and `nats` with JetStream enabled (`-js`, file store on a named volume); `make up` / `make down` → `make up` reports all three healthy, `make down -v` removes the volumes
  - [ ] 0.3.2 `internal/store`: pgx/v5 pool and `WithTx(ctx, fn)` that rolls back on error or panic (D-29, D-31) → `TestWithTxCommitsAndRollsBack` (integration)
  - [ ] 0.3.3 Own migration runner: embedded `migrations/NNNN_name.sql`, `schema_migrations` table with checksums, advisory lock, applied in order, edited file refused (D-29); `agentpayd migrate` calls it → `TestMigrateFresh`, `TestMigrateIdempotent`, `TestMigrateRefusesEditedFile`; `make migrate`
  - [ ] 0.3.4 `internal/clock` (`Clock` + `Fake`, D-32) and `internal/config` (env loading incl. `REDIS_URL`, `NATS_URL`; validation; refuses any network other than `eip155:84532`, D-06) → `TestConfigRejectsMainnet`, `TestConfigRequiresMasterKey`
- [ ] **0.4 Money package (internal/money, D-08)**
  - [ ] 0.4.1 `Amount` (int64 atomic USDC units), `Add`/`Sub` returning an overflow error, comparisons → `TestAmountArithmetic` table incl. overflow and negative results
  - [ ] 0.4.2 Pure `Parse("0.05")`, `ParseUnits("50000")`, `String()`, `Format()`; JSON marshals as a decimal string of units; more than 6 decimals rejected → `TestParseFormatRoundTrip`, `FuzzParse` seed corpus runs in `make test`
- [ ] **0.5 CI and exit review**
  - [ ] 0.5.1 `.github/workflows/pr.yml` (D-37): Go `fmt-check vet lint test race` plus `test-integration` against Postgres, Redis and NATS (JetStream) service containers; Python and web jobs skip cleanly while `agent/` and `web/` are empty → green on `main`
  - [ ] 0.5.2 Docs sync: repo tree vs the layout in design-decisions.md, Makefile targets vs testing.md §12, compose services vs D-36 → diff reviewed (commit SHA)
  - [ ] 0.5.3 M0 exit review: link evidence for each roadmap M0 exit criterion, update CHANGELOG.md and memory.md, tag `v0.0.1` → all criteria linked, tag exists

---

## 1. M1 — Vertical slice: Python agent → gateway → 402 → signed USDC → facilitator → paid API

- [ ] **1.1 x402 codec (internal/x402, pure, D-03)**
  - [ ] 1.1.1 Wire types `PaymentRequired`, `PaymentRequirements`, `PaymentPayload`, `SettleResponse` exactly as in x402-protocol.md → compiles, godoc links each field to the spec
  - [ ] 1.1.2 Base64-JSON encode/decode for `PAYMENT-REQUIRED`, `PAYMENT-SIGNATURE`, `PAYMENT-RESPONSE`; strict (wrong `x402Version`, scheme other than `exact`, network other than `eip155:84532` rejected) → golden files in `internal/x402/testdata/*.golden` (`TestCodecGolden`), `FuzzDecodePaymentSignature`
  - [ ] 1.1.3 Pure `Match(req, payload, now)` (amount, `payTo`, asset, network, `validAfter`/`validBefore` window) → `TestMatch` table, one row per mismatch
- [ ] **1.2 EVM signing and keys (internal/evm, internal/signer)**
  - [ ] 1.2.1 EIP-712 domain for Base Sepolia USDC (`name`/`version` read once from the contract and cached, `chainId` 84532, `verifyingContract`) and the EIP-3009 `TransferWithAuthorization` typed-data hash → `TestTypedDataHashVector` matches a vector produced by an independent implementation, committed in `testdata/`
  - [ ] 1.2.2 Pure `BuildAuthorization(from, to, value, validAfter, validBefore, nonce)` and a crypto-random 32-byte nonce (D-16, D-19) → `TestBuildAuthorization` table; `TestSignatureRecoversToSigner`
  - [ ] 1.2.3 `Signer` interface and encrypted-key signer: one key per agent, AES-GCM with the master key from env, ciphertext only in Postgres (D-21) → `TestEncryptedSignerRoundTrip`, `TestWrongMasterKeyFails`, `TestSignerNeverLogsKey` (captures slog output)
- [ ] **1.3 Facilitators (D-04)**
  - [ ] 1.3.1 `Facilitator` interface (`Verify`, `Settle`, `Supported`) and HTTP client with timeouts → `TestFacilitatorClient` against `httptest`
  - [ ] 1.3.2 `cmd/mockfacilitator`: `/verify` (real signature check via `internal/evm`), `/settle` (records the nonce, rejects reuse like the USDC contract), `/supported`, `POST /_scenario` switch (only `ok` for now; faults in 2.6.3) → `TestMockSettleRejectsReusedNonce`
  - [ ] 1.3.3 Find and validate the public testnet facilitator URL: `/supported` lists `exact` on `eip155:84532` → response saved in memory.md, URL recorded in x402-protocol.md and config default
- [ ] **1.4 Seller side: demo merchant and gateway (D-02, D-05)**
  - [ ] 1.4.1 `cmd/demo-merchant`: market data, fundamentals, news, sentiment, premium report with canned JSON; `?delay_ms=` and `?fail=1` test knobs → handler tests
  - [ ] 1.4.2 `services` migration and seed (D-24): market data $0.05, fundamentals $0.10, news $0.02, sentiment $0.15, premium report $0.80 → `TestSeedPrices` reads `50000`, `100000`, `20000`, `150000`, `800000` units
  - [ ] 1.4.3 Gateway: request without `PAYMENT-SIGNATURE` → `402` with `PAYMENT-REQUIRED` built from the catalog → `TestGateway402Golden`
  - [ ] 1.4.4 Gateway paid path in D-05 order: decode → `verify` → forward → `settle` only on upstream 2xx → `PAYMENT-RESPONSE` → `TestGatewaySettlesAfterUpstream`, `TestGatewayNoSettleOnUpstreamFailure`
- [ ] **1.5 Buyer side: agents and minimal purchase path**
  - [ ] 1.5.1 `internal/httpapi` skeleton: `net/http` routing, bearer auth (agent key) and admin-token middleware (D-20), problem+json errors (D-33), slog JSON with request ID, `/livez`, `/readyz` (Postgres ping + migrations applied), `/metrics` (D-34) → handler tests incl. `TestProblemJSONShape`, `TestReadyzFailsWithoutDB`
  - [ ] 1.5.2 `agents`, `api_keys` (SHA-256), `wallets` (address, encrypted key) migrations; `POST /v1/agents` creates agent + EOA and returns the key once (D-20, D-21) → `TestCreateAgentShowsKeyOnce` (integration)
  - [ ] 1.5.3 Minimal `POST /v1/purchases {service_id}`: call gateway → 402 → match → sign → retry with `PAYMENT-SIGNATURE` → return upstream body and settlement; payment row written at the end (no ledger or state machine yet, that is M2) → `TestMinimalPurchaseMock` (integration, mockfacilitator)
  - [ ] 1.5.4 Compose adds `agentpayd all`, `demo-merchant`, `mockfacilitator`; `FACILITATOR=mock|public` switch (D-36) → `make up`, then one `curl` purchase returns 200 with a `PAYMENT-RESPONSE`
- [ ] **1.6 Python client and research agent (agent/)**
  - [ ] 1.6.1 `agentpay` client package (stdlib + `httpx`, D-29): `list_services`, `get_budget`, `purchase` (generates `Idempotency-Key`), problem+json → typed exceptions → `test_client.py` using `httpx.MockTransport`
  - [ ] 1.6.2 `research_agent.py` scripted mode: for a ticker, buys market data, news and sentiment, prints a short report with total spend → `test_research_agent_smoke` (marked `integration`, runs against compose)
  - [ ] 1.6.3 `pyproject.toml` (Python 3.12), `ruff` and `pytest` in `pr.yml` → Python job green
- [ ] **1.7 First real testnet payment**
  - [ ] 1.7.1 Faucet runbook: create the agent EOA, fund it with Base Sepolia USDC (D-06), check balance → runbook in memory.md, balance visible on sepolia.basescan.org
  - [ ] 1.7.2 `make testnet-smoke`: with `FACILITATOR=public`, the research agent buys market data ($0.05) → tx hash recorded in CHANGELOG.md and the roadmap M1 evidence; basescan shows a 50000-unit USDC transfer to `payTo`
- [ ] **1.8 Docs sync and exit review**
  - [ ] 1.8.1 Re-read x402-protocol.md (headers, field names, EIP-712 domain, facilitator URL) and api-design.md (agents, purchases, errors, health endpoints) against the code; fix whichever is wrong → diff reviewed
  - [ ] 1.8.2 M1 exit review: link evidence, update CHANGELOG.md and memory.md (EIP-712 domain gotchas, facilitator quirks), tag `v0.1.0` → all criteria linked, tag exists

---

## 2. M2 — Financial core: ledger, payment state machine, idempotency, atomic budget reservation

- [ ] **2.1 Ledger (internal/ledger, D-09, D-10)**
  - [ ] 2.1.1 `journal_entries` + `postings` migration (`BIGINT` amounts, append-only: trigger rejects `UPDATE`/`DELETE`) → `TestPostingsAreAppendOnly` (integration)
  - [ ] 2.1.2 Pure posting builders `Fund`, `Reserve`, `Settle`, `Release` over the D-10 accounts → `TestBuildersSumToZero`, `TestBuilderAccounts` tables
  - [ ] 2.1.3 Deferred constraint trigger: postings of each entry sum to zero at `COMMIT` → `TestUnbalancedEntryFailsAtCommit` (inserts raw unbalanced rows, bypassing Go)
  - [ ] 2.1.4 `Ledger.Post(tx, entry)` (Go-side zero-sum check first) and `Balance(account)` → integration tests
- [ ] **2.2 Budgets and atomic reservation (internal/agent, D-11, D-12)**
  - [ ] 2.2.1 `budgets` migration (CHECKs: amounts ≥ 0) and top-up = `Fund` entry + limit update in one `WithTx` → `TestTopUpUpdatesCounterAndLedger`
  - [ ] 2.2.2 `Reserve` = the D-12 conditional `UPDATE` + `Reserve` entry in the same transaction; 0 rows → `ErrInsufficientBudget` → `TestReserveInsufficientBudget`
  - [ ] 2.2.3 `Settle` and `Release` move counters and post entries in the same transaction → `TestSettleAndReleaseMatchLedger`
  - [ ] 2.2.4 `TestConcurrentReservationsNeverOverspend`: 1,000 goroutines reserve $0.05 against a $10.00 limit → exactly 200 succeed, `reserved = 10.00`, counters equal ledger, green under `-race`
  - [ ] 2.2.5 Planted failure: run the test with the `WHERE` guard removed (`-tags plant_noguard`) → test fails; result noted in testing.md §7
- [ ] **2.3 Payment state machine (internal/payment, pure, D-13)**
  - [ ] 2.3.1 Encode the D-13 edge cases agreed in planning (reservation failure `CREATED → DENIED` with APPROVED+RESERVED in one tx; `abandon` `RESERVED`/`SIGNED → FAILED` when `validBefore − now < 30 s`) as transition-table rows → table tests cover each edge
  - [ ] 2.3.2 `State`, `Event`, pure `Next(state, event) (State, error)` → `TestNextEveryPair` enumerates every (state, event) pair: legal pairs match the table, every other pair returns `ErrIllegalTransition`
  - [ ] 2.3.3 Terminal states have no outgoing edges; `UNKNOWN` leaves only on reconciler events → `TestTerminalStatesAreFinal`, `TestUnknownExitsOnlyViaReconciler`
- [ ] **2.4 Buyer orchestrator with persist-before-acting (D-14, D-16)**
  - [ ] 2.4.1 `payments` + `payment_events` migrations; `Transition(tx, id, event)` calls `Next`, updates with `WHERE state = $from`, appends an event row → `TestTransitionRejectsStaleState` (integration)
  - [ ] 2.4.2 Purchase path rewritten as `CREATED → APPROVED → RESERVED → SIGNED → SUBMITTED → SETTLED`, each state committed before the side effect it enables; nonce and signed authorization stored before submit → `TestCommitBeforeSideEffect` (fakes record call order), `TestPurchaseEventOrder` (integration)
  - [ ] 2.4.3 Definite failures (insufficient budget, verify rejected, settle rejected) → terminal state + release in one transaction → `TestDefiniteFailureReleasesBudget`
  - [ ] 2.4.4 Retries reuse the stored signed authorization, never re-sign (D-16) → `TestRetryReusesAuthorization`; mockfacilitator rejects the second settle of the same nonce
  - [ ] 2.4.5 Settled purchase posts `Settle` to `agent:{id}:spent` and records `tx_hash` → `TestSettledPurchaseLedger` (integration)
- [ ] **2.5 Idempotency (internal/idempotency, D-15)**
  - [ ] 2.5.1 `idempotency_keys` (agent, key, body SHA-256, payment ID, stored response, `expires_at` = 7 days); `Idempotency-Key` required on `POST /v1/purchases` → `TestIdempotentReplaySameResponse`, `TestIdempotencyKeyDifferentBody409`, `TestMissingIdempotencyKey400`
  - [ ] 2.5.2 Same key sent concurrently → one payment (`INSERT … ON CONFLICT DO NOTHING`, then read) → `TestIdempotencyConcurrentSameKey` (50 goroutines, 1 payment, 1 settle)
  - [ ] 2.5.3 Expiry sweeper goroutine using `Clock` → `TestIdempotencyExpiry` with the fake clock
- [ ] **2.6 UNKNOWN outcomes and crash safety (D-17)**
  - [ ] 2.6.1 Timeout or connection loss after `SUBMITTED` → `UNKNOWN`, budget stays reserved → `TestSubmitTimeoutBecomesUnknown`
  - [ ] 2.6.2 Same idempotency key while `UNKNOWN` returns the existing payment, never a new one → `TestUnknownBlocksNewPaymentForKey`
  - [ ] 2.6.3 mockfacilitator scenarios `verify_5xx`, `settle_5xx`, `settle_timeout`, `settle_lost_response` (records the nonce as used, then drops the connection) → one unit test per scenario
  - [ ] 2.6.4 Restart recovery sweep (runs in the `worker` mode, D-01): `SUBMITTED` → `UNKNOWN`; never-sent `RESERVED`/`SIGNED` resumed or abandoned per D-13/D-17 (D-14) → `TestStartupRecoverySweep` (seeds rows, restarts the service)
  - [ ] 2.6.5 Failpoint hook compiled only with `-tags failpoint`: `AGENTPAY_FAILPOINT=<name>` makes the process `SIGKILL` itself at that point → `TestFailpointDisabledWithoutTag`, one manual kill run noted in memory.md
- [ ] **2.7 Invariant audit**
  - [ ] 2.7.1 `agentpayd audit` + `make audit`: runs INV-1..INV-6 (testing.md §6), prints violating rows, exits non-zero → `TestAuditDetectsPlantedViolations` (one fixture per invariant)
- [ ] **2.8 Docs sync and exit review**
  - [ ] 2.8.1 Re-read data-model.md (ledger, budgets, payments, idempotency tables) and system-design.md (state machine, transaction boundaries, crash points) against the code → diff reviewed
  - [ ] 2.8.2 M2 exit review: link evidence, update CHANGELOG.md and memory.md (reservation SQL, UNKNOWN rules), tag `v0.2.0` → all criteria linked, tag exists

---

## 3. M3 — Agentic platform: marketplace, policy engine, multi-agent, reconciliation, Redis

- [ ] **3.1 Marketplace (internal/catalog, D-24)**
  - [ ] 3.1.1 `GET /v1/services` (agent auth) and `POST /v1/services` (admin) with validation (price > 0, testnet network, valid `payTo`) → handler + integration tests
  - [ ] 3.1.2 Gateway routes come from the catalog and reload on change → `TestNewServiceRoutableWithoutRestart`
- [ ] **3.2 Policy engine (internal/policy, D-22)**
  - [ ] 3.2.1 Policy JSON type with validation; `PUT /v1/agents/{id}/policy` → `TestPolicyValidation`
  - [ ] 3.2.2 Pure rules: status, merchant/service allowlist, network/asset allowlist, per-tx max, daily limit, approval threshold, each with a reason code → one table test per rule incl. boundaries (`= limit` allowed, `limit + 1 unit` denied)
  - [ ] 3.2.3 `Evaluate(policy, request, usage) Decision` applies rules in D-22 order, first failure wins → `TestEvaluateOrder`
  - [ ] 3.2.4 Usage (today's spent + reserved, UTC day) read inside the purchase transaction; `CREATED → APPROVED | DENIED`; a denial writes no ledger rows → `TestPolicyDeniedWritesNoLedger` (integration)
  - [ ] 3.2.5 `POST /v1/policy/evaluate` dry run for the simulator (wireframes §8) → `TestEvaluateDryRunHasNoSideEffects`
  - [ ] 3.2.6 Planted failure: drop the per-tx rule or swap two rules → `TestEvaluateOrder` and the per-tx table fail; noted in testing.md §7
- [ ] **3.3 Human approval (D-23)**
  - [ ] 3.3.1 `needs_approval` keeps the payment in `CREATED`; admin approve/deny endpoints per api-design.md → `TestApprovalFlow` (integration)
  - [ ] 3.3.2 Purchase above threshold returns `202` + payment ID; Python client `purchase(wait=True)` polls `GET /v1/payments/{id}` → `test_purchase_waits_for_approval`
- [ ] **3.4 Multi-agent**
  - [ ] 3.4.1 Agent list/detail, pause/resume and budget top-up endpoints (wireframes endpoint index) → handler tests
  - [ ] 3.4.2 Each agent has its own wallet and budget; a paused agent is denied by the status rule → `TestAgentsIsolated` (3 agents in parallel, no cross-agent movement)
- [ ] **3.5 Reconciler (internal/reconcile, D-18)**
  - [ ] 3.5.1 `AuthorizationReader` interface: real `authorizationState(payer, nonce)` via go-ethereum RPC, fake backed by mockfacilitator's used-nonce set → `TestAuthorizationStateRPC` (recorded response), fake unit tests
  - [ ] 3.5.2 Reconciler goroutine (in the `worker` mode): used → `SETTLED`; unused and `validBefore` passed → `FAILED` + release; unused and still valid → recheck later → `TestReconcileBranches` table with fake reader and fake clock
  - [ ] 3.5.3 Best-effort tx hash from the `AuthorizationUsed` log → `TestFindTxHashFromLog` with a recorded log fixture
  - [ ] 3.5.4 Reconciliation endpoints (queue, status, sweep, check, resolve) per wireframes §6 → handler tests
  - [ ] 3.5.5 `TestSettleLostResponseReconcilesToSettled`: `settle_lost_response` → `UNKNOWN` → reconciler → `SETTLED`, exactly one settlement, `make audit` clean
- [ ] **3.6 Daily report**
  - [ ] 3.6.1 Daily report job: settled payments vs on-chain USDC transfers to each `payTo` for the day; mismatches stored and served → `TestDailyReportFlagsMismatch` with fixtures; one real report against Base Sepolia saved as evidence
- [ ] **3.7 Redis: rate limiting and catalog cache (internal/ratelimit, internal/cache, D-42)**
  - [ ] 3.7.1 `ratelimit.Limiter` interface with an in-memory fake, and a Redis token bucket in **one Lua script** (per agent; rate and burst from config; `now` passed in as an argument so tests control time) → `TestTokenBucketLua` (integration, compose Redis): burst allowed, next request denied, refill after the passed-in time advances
  - [ ] 3.7.2 Limiter middleware on `POST /v1/purchases`: over the limit → `429 rate_limited` problem+json with `Retry-After`; checked before any payment row is written → `TestRateLimited429NoPaymentRow`
  - [ ] 3.7.3 Fail-open: any Redis error allows the request, logs `ratelimit_fail_open` and increments `agentpay_ratelimit_fail_open_total`; the D-12 budget still caps spend → `TestLimiterFailsOpen` (unit, failing client), `TestPurchaseSucceedsWhenRedisDown` (integration, Redis container stopped)
  - [ ] 3.7.4 `cache.Cache` interface + Redis impl; `GET /v1/services` cached 60 s, invalidated on `POST /v1/services`; Redis down falls through to Postgres → `TestCatalogCacheInvalidatedOnWrite`, `TestCatalogFallsThroughWhenRedisDown`
- [ ] **3.8 Docs sync and exit review**
  - [ ] 3.8.1 Re-read api-design.md (services, policy, approvals, reconciliation, `429 rate_limited`), data-model.md (policies, reconciliation tables) and system-design.md (reconciler loop, Redis jobs and fail-open) against the code → diff reviewed
  - [ ] 3.8.2 M3 exit review: link evidence, update CHANGELOG.md and memory.md (policy order, reconciler timing, Lua token bucket notes), tag `v0.3.0` → all criteria linked, tag exists

---

## 4. M4 — Events and tools: transactional outbox → NATS JetStream, webhooks, MCP server

- [ ] **4.1 Transactional outbox (internal/outbox, D-25)**
  - [ ] 4.1.1 `outbox_events` migration; `payment.settled/failed/denied/unknown` inserted in the same transaction as the transition → `TestOutboxSameTransaction` (rolled-back transition leaves no event)
  - [ ] 4.1.2 Relay (worker mode) claims unpublished batches with `FOR UPDATE SKIP LOCKED` → `TestTwoRelaysNeverDoubleClaim`
- [ ] **4.2 NATS JetStream (internal/events, D-43)**
  - [ ] 4.2.1 `internal/events` wrapper over `nats.go`; the worker ensures stream `AGENTPAY_EVENTS` on start (subjects `agentpay.events.>`, file storage, 7-day / 512 MiB limits, 2-minute duplicate window), idempotently → `TestEnsureStreamIdempotent` (integration, compose NATS; second call changes nothing)
  - [ ] 4.2.2 Relay publishes each row with `Nats-Msg-Id = event_id`, waits for the PubAck, then marks the row published → `TestRelayPublishesAndMarks`, `TestRelayCrashAfterPublishNoDuplicateDelivery` (publish, skip the mark, restart: JetStream dedupes, one stream message)
  - [ ] 4.2.3 Durable consumers in the worker, explicit ack, max 8 deliveries: `webhooks` (4.3), `reconcile-trigger` (`payment.unknown` → immediate reconcile attempt; polling stays the backstop, D-18), `stats` (refresh dashboard aggregates) → `TestConsumersSurviveRestart`, `TestUnknownEventTriggersReconcile`
  - [ ] 4.2.4 Idempotent consumers: `processed_events (consumer, event_id)` row inserted in the same transaction as the handler's effect; a duplicate is acked and skipped → `TestConsumerRedeliveryIsIdempotent`
  - [ ] 4.2.5 NATS-down test: stop the NATS container, purchases still succeed, outbox backlog grows (`agentpay_outbox_pending`), restart NATS, backlog drains → `TestOutboxDrainsAfterNatsOutage` (every event delivered once to the webhook receiver, none lost)
- [ ] **4.3 Webhooks (D-26)**
  - [ ] 4.3.1 Endpoint CRUD and secret rotation per wireframes §7 → handler tests
  - [ ] 4.3.2 Pure HMAC-SHA256 `Sign(secret, timestamp, body)` and `Verify` → `TestWebhookSignatureVector` (fixed vector), `TestVerifyRejectsTampered`
  - [ ] 4.3.3 Pure backoff `NextAttempt(attempt, now)`; the `webhooks` consumer NAKs with that delay, max 8 attempts, then marks the delivery `dead` → `TestBackoffSchedule` table; `TestDeliveryGoesDeadAfter8` against a failing `httptest` receiver
  - [ ] 4.3.4 Event ID header for consumer dedupe; manual replay endpoint → `TestReplayKeepsEventID`
- [ ] **4.4 MCP server (cmd/agentpay-mcp, D-27)**
  - [ ] 4.4.1 Stdio JSON-RPC framing; `initialize` and `tools/list` → `TestMCPTranscriptGolden`
  - [ ] 4.4.2 `tools/call` for `list_services`, `get_budget`, `purchase` (generates `Idempotency-Key`) over the HTTP API with the agent key → `TestMCPToolsCall` against `httptest`
  - [ ] 4.4.3 Use it from a real MCP client (config snippet in README) → transcript of one paid call saved as evidence
- [ ] **4.5 Docs sync and exit review**
  - [ ] 4.5.1 Re-read api-design.md (webhook payload and headers, MCP tools) and system-design.md (outbox, relay, stream and consumers) against the code → diff reviewed
  - [ ] 4.5.2 M4 exit review: link evidence, update CHANGELOG.md and memory.md (JetStream dedupe window, consumer ack rules), tag `v0.4.0` → all criteria linked, tag exists

---

## 5. M5 — Dashboard: Next.js operator console and stats API

- [ ] **5.1 Admin and stats API**
  - [ ] 5.1.1 `GET /v1/stats/overview` and `GET /v1/stats/volume` (SQL aggregates, money as unit strings), cached 30 s via `cache.Cache` and refreshed by the `stats` consumer (D-42, D-43) → `TestStatsOverview` (integration, seeded data)
  - [ ] 5.1.2 `GET /v1/payments` filters + cursor pagination, `/events` and `/ledger` sub-resources → `TestPaymentsCursorPagination`
  - [ ] 5.1.3 Admin token and localhost CORS for the dashboard (D-20) → `TestAdminRoutesRequireToken`
- [ ] **5.2 App shell and own components (web/, D-28)**
  - [ ] 5.2.1 Next.js App Router + TypeScript on Node 22 (D-39), ESLint; web job in `pr.yml` runs lint, build and tests → web job green
  - [ ] 5.2.2 Shell: left nav, `Sandbox · Base Sepolia` badge, phone-width collapse (wireframes "Shared shell") → manual check at 375 px, screenshot
  - [ ] 5.2.3 Own components (no UI kit): `Table` (empty/loading/error), `StatusChip` (fixed colour map), `Money` (BigInt formatting, no `parseFloat`), `Hash` (middle-truncate + copy), `ConfirmDialog` → `Money.test.tsx`, `StatusChip.test.tsx`
  - [ ] 5.2.4 Typed API client (admin token, problem+json → error banner) → `api.test.ts`
  - [ ] 5.2.5 Hand-written SVG volume chart → renders sample data, `Chart.test.tsx` snapshot
- [ ] **5.3 Screens (one per wireframes.md section)**
  - [ ] 5.3.1 Overview: KPIs, volume chart, recent payments → matches wireframes §1
  - [ ] 5.3.2 Agents: list and register-agent modal (key shown once) → §2
  - [ ] 5.3.3 Agent detail: budget, policy editor, payments, top-up modal, pause/resume → §3
  - [ ] 5.3.4 Marketplace: service list and register-service form → §4
  - [ ] 5.3.5 Transactions: filtered list → §5
  - [ ] 5.3.6 Payment detail: state timeline, ledger postings, tx hash linked to sepolia.basescan.org, approve/deny → §5
  - [ ] 5.3.7 Reconciliation: queue, mismatches, sweep, check, resolve → §6
  - [ ] 5.3.8 Webhooks: endpoints, deliveries, replay → §7
  - [ ] 5.3.9 Agent simulator screen: service checkboxes, live summary in integer units, debounced evaluate, run log → §8
  - [ ] 5.3.10 `POST /v1/simulator/runs` + `GET /v1/simulator/runs/{id}`: the backend replays the research agent's purchases for the chosen agent → `TestSimulatorRunCreatesPayments` (integration)
- [ ] **5.4 Docs sync and exit review**
  - [ ] 5.4.1 Walk every screen against wireframes.md and its endpoint index; update wireframes.md and api-design.md where the build differs → diff reviewed, screenshots linked
  - [ ] 5.4.2 M5 exit review: link evidence, update CHANGELOG.md and memory.md, tag `v0.5.0` → all criteria linked, tag exists

---

## 6. M6 — Kubernetes on AWS: Helm charts, OCI chart store, kind rehearsal, minimal EKS via Terraform, Argo CD GitOps

Runbooks for every command in this section live in [deployment.md](docs/deployment.md). Order inside the milestone:
charts and CI first (6.1, 6.2), then the GitOps layout rehearsed on kind (6.3), and only then real AWS (6.4, 6.5), so
nothing is debugged on a cluster that bills by the hour.

- [ ] **6.1 Two Helm charts (deploy/helm/agentpay-platform, deploy/helm/agentpay; D-44, D-47, D-49)**
  - [ ] 6.1.1 Skeletons for both charts: `Chart.yaml` (SemVer `version`, `appVersion`), `_helpers.tpl` (names, common labels, image refs) and the same shared pod-spec helper in each, which always sets requests/limits, liveness (`/livez`) and readiness (`/readyz`) probes, `runAsNonRoot`, a read-only root filesystem and `terminationGracePeriodSeconds: 32` (D-49) → `helm lint` passes on both charts
  - [ ] 6.1.2 `agentpay-platform`: own templates for Postgres 16 (single-pod StatefulSet, 5 GiB gp3 PVC; `postgres.external.enabled=true` renders no Postgres, D-47) and Redis (single-pod Deployment, no PVC, D-42), with stable Service names the app chart takes from values → `helm template` with both switch values; no third-party images other than `postgres`, `redis` and NATS
  - [ ] 6.1.3 `agentpay-platform`: official `nats` chart as its only dependency, version pinned in `Chart.yaml` and `Chart.lock`, one replica, JetStream file store on a 1 GiB PVC (D-43) → `helm dependency build` reproducible, `Chart.lock` committed
  - [ ] 6.1.4 `agentpay-platform`: nightly `pg_dump` CronJob writing to `backups/` on the Postgres volume, keeping 7 dumps; disabled when `postgres.external.enabled` (D-47) → `kubectl create job --from=cronjob/agentpay-pgdump` on kind leaves a dump that restores into a scratch DB
  - [ ] 6.1.5 `agentpay`: own templates for `api`, `gateway`, `worker` (one Deployment each, same image, `args: [<mode>]`, D-01; worker `replicas: 1`, `strategy: Recreate`, D-49), `web`, `demo-merchant` and `mockfacilitator` (behind `mockfacilitator.enabled`), with Services and one ConfigMap; platform endpoints come from values; secrets only referenced from `agentpay-secrets` (D-48) → `helm template` renders six Deployments, each mode with the right `args`, and no Secret object
  - [ ] 6.1.6 Migrate hook Job running `agentpayd migrate` in the `agentpay` chart: `helm.sh/hook: pre-install,pre-upgrade` (Argo CD runs it as **PreSync**, D-44), delete policy `before-hook-creation,hook-succeeded`, backoff limit; app pods stay not-ready until `schema_migrations` reaches the version they were built for → on a **fresh** kind cluster (platform installed, then app) the Job completes before any app pod turns ready and `/readyz` is 200 only afterwards; repeated on an upgrade
  - [ ] 6.1.7 Values files per chart: `values.yaml` (minimal defaults), `values-kind.yaml` (`standard` storage class, mockfacilitator on), `values-eks.yaml` (GHCR images, `gp3`, `ingress.enabled=false`) → `helm template` for each; a script sums requests of both charts **plus** the Argo CD values (6.4.7) and compares them with one `t4g.medium`'s allocatable; the sum is printed in deployment.md (D-46)
  - [ ] 6.1.8 `values.schema.json` for each chart (required keys, enums for facilitator mode, resource shapes, image tag pattern) → `helm lint` passes on every values file and rejects a planted bad value (`replicas: "two"`)
  - [ ] 6.1.9 Post-sync smoke in the `agentpay` chart: a `helm test` hook pod (`curlimages/curl`, non-root) that hits `/readyz` on the api and gateway, and a `smoke` Job annotated `argocd.argoproj.io/hook: PostSync` (`smoke.enabled`, on in `values-kind.yaml`) that checks `/readyz` and makes one purchase through `mockfacilitator` → `helm test agentpay` passes on kind; in the kind rehearsal (6.3.3) the PostSync Job succeeds and the Application stays Healthy
  - [ ] 6.1.10 Expand/contract migration rule (D-44) documented in `migrations/README.md` and checked: readiness requires schema `>=` built version → `TestReadyzAcceptsNewerSchema`; a CI check fails a migration that drops/renames a column in the same release that stops using it
- [ ] **6.2 Images, CI checks, OCI store and the bump PR (D-37, D-45)**
  - [ ] 6.2.1 Multi-arch Dockerfiles (distroless `nonroot`) for `agentpayd`, `demo-merchant`, `mockfacilitator` and `web`, built with `docker buildx` for `linux/amd64,linux/arm64` → `docker buildx imagetools inspect` lists both platforms; the arm64 image starts under emulation
  - [ ] 6.2.2 `pr.yml` chart job: `helm lint` + `helm template … | kubeconform -strict -summary` for both charts and each values file, plus `kubeconform` on `deploy/gitops/**` with the Argo CD CRD schemas and a check that every `targetRevision` is an exact SemVer → job green; a planted invalid manifest and a planted `targetRevision: "*"` each fail it
  - [ ] 6.2.3 `release.yml` on a `v*` tag: push images to `ghcr.io/bibekgupta3333/agentpay-*` and `helm package` + `helm push` **both** charts to `oci://ghcr.io/bibekgupta3333/charts`, chart version and `appVersion` from the tag; packages set to public → `helm show chart oci://ghcr.io/bibekgupta3333/charts/{agentpay-platform,agentpay} --version X.Y.Z` works from a clean machine without `helm registry login`
  - [ ] 6.2.4 `release.yml` bump step: after the push, open a PR that bumps `targetRevision` and image tags in `deploy/gitops/{kind,eks}/` to the new version, using only `GITHUB_TOKEN` (no AWS or cluster credentials, D-37, D-46) → a test tag (`v0.6.0-rc.1`) opens a PR whose diff touches only version fields
  - [ ] 6.2.5 kind smoke test (plain Helm path): `make kind-up` creates a kind cluster, loads the images, `make k8s-secrets`, installs `agentpay-platform` then `agentpay` with `values-kind.yaml`, runs `helm test`, one mock purchase over `kubectl port-forward`, then `make audit`; added to `nightly.yml` → first nightly run green
- [ ] **6.3 GitOps layout and kind rehearsal (deploy/gitops, D-48, D-50)**
  - [ ] 6.3.1 `make k8s-secrets` (kind only): builds `agentpay-secrets` (`POSTGRES_PASSWORD`, `DATABASE_URL`, admin token, wallet master key) from local `.env` with `kubectl create secret … --dry-run=client -o yaml | kubectl apply -f -`; never echoes values → re-run is a no-op; `kubectl describe secret` lists the keys
  - [ ] 6.3.2 `deploy/gitops/{kind,eks}/`: a root Application (app-of-apps) and two multi-source Applications, `agentpay-platform` (sync-wave 0) and `agentpay` (sync-wave 1), each with the chart from GHCR OCI at a pinned version plus its `values-<env>.yaml` from git; sync policy automated, `prune: true`, `selfHeal: true`, `ServerSideApply=true`; `Prune=false` on the platform PVCs → `kubeconform` (Argo CD CRD schemas) passes; `git grep` finds no Secret and no floating version under `deploy/gitops/`
  - [ ] 6.3.3 `make kind-argocd`: kind cluster, Argo CD from the same pinned chart and minimal values file Terraform uses (6.4.7), `make k8s-secrets`, then the kind root Application → `argocd app list` shows root, `agentpay-platform` and `agentpay` Synced/Healthy; **wave order observed**: `agentpay-platform` Healthy before `agentpay` starts syncing, and the PreSync migrate Job ran and completed before the app Deployments rolled (`TestArgoWaveOrder`, `k8s` tag, from Application and Job timestamps)
  - [ ] 6.3.4 Rehearse the release loop on kind: merge a bump to a second RC, check it first with `argocd app diff` (only versions change), watch the sync (PreSync migrate re-runs, PostSync smoke passes), then a `kubectl scale` drift and a `git revert` rollback → `TestArgoDriftSelfHeal` and `TestArgoRollbackByRevert` (`k8s` tag) green on kind; output saved for comparison with EKS
- [ ] **6.4 Minimal EKS with Terraform (deploy/terraform/bootstrap + deploy/terraform/eks, D-46, D-48, D-50)**
  - [ ] 6.4.1 `deploy/terraform/bootstrap` root module (applied once, never destroyed by `eks-down`): state bucket (private, Block Public Access, versioned, SSE-KMS, bucket policy limited to the operator principal); `eks` backend uses it with `use_lockfile = true`, no DynamoDB → `terraform init` uses S3; a second concurrent `terraform plan` is refused by the lock; `aws s3api get-public-access-block` shows all four blocks on
  - [ ] 6.4.2 VPC with public subnets only and **no NAT gateway**; the node group's subnet in one AZ (D-47, D-49) → `terraform validate`; saved `terraform plan` shows no `aws_nat_gateway`
  - [ ] 6.4.3 EKS cluster (current standard-support version) and one managed node group of `t4g.medium` Spot, min 1 / max 2; VPC CNI addon with prefix delegation enabled → `make eks-up`, then `kubectl get nodes -o wide` shows one arm64 node and the node's allocatable pods is above the non-prefix limit (17)
  - [ ] 6.4.4 EBS CSI addon with an **IRSA** role (cluster OIDC provider; no Pod Identity agent) and a default `gp3` StorageClass → a test PVC binds on gp3; `kubectl get ds -n kube-system` shows no `eks-pod-identity-agent`
  - [ ] 6.4.5 `aws_budgets_budget` in `deploy/terraform/bootstrap` (default USD 30/month, actual and forecast email alerts), outside the destroy path of `make eks-down` → plan shows it; the subscription email is confirmed and one alert is received (temporarily lowered threshold, then restored)
  - [ ] 6.4.6 Secrets: SSM SecureString parameters under `/agentpay/eks/*` created out of band (`aws ssm put-parameter`, never in tfvars); Terraform reads them (`aws_ssm_parameter`, decrypted) and creates the `kubernetes_secret` `agentpay-secrets` (D-48) → `kubectl describe secret agentpay-secrets` lists the keys; `git grep` and the plan output show no values
  - [ ] 6.4.7 Argo CD bootstrap: `helm_release` of the official `argo-cd` chart at a pinned version with minimal values (one replica each of controller, repo-server, server and redis; dex, notifications and applicationset off; small requests; ClusterIP server), then the root Application pointing at `deploy/gitops/eks/`; admin password from the initial secret, rotated once → one `make eks-up` from empty succeeds; Argo CD pods Running within their requests; UI reachable over `kubectl port-forward`; initial admin secret deleted
- [ ] **6.5 First real AWS deploy and GitOps operations (D-46, D-50)**
  - [ ] 6.5.1 First deploy by **merging a bump PR** (no `helm` or `kubectl apply` by hand) → screenshot of `argocd app list` with all three Applications Synced/Healthy at the pinned version; PostSync `/readyz` check green
  - [ ] 6.5.2 Real testnet payment on EKS: `FACILITATOR=public`, `make testnet-smoke` against the EKS api over `kubectl port-forward` → tx hash recorded in CHANGELOG.md and the roadmap M6 evidence
  - [ ] 6.5.3 Self-heal drift test: `kubectl scale deploy/agentpay-api --replicas=0` → Argo CD reverts it to the git value without anyone syncing; Application events and `kubectl get deploy` before/after saved
  - [ ] 6.5.4 Rollback by `git revert` of the bump commit → Argo CD syncs back to the previous pinned versions, the Applications return to Synced/Healthy, a mock or smoke purchase works; `argocd app history` and the revert commit linked
  - [ ] 6.5.5 Teardown order verified and encoded in `make eks-down`: delete the root Application with cascade, then delete the PVCs it leaves behind (`Prune=false` and StatefulSet claims) and wait until their EBS volumes are gone (any `Retain` volume is deleted explicitly), then `terraform destroy`; state bucket and budget stay; record hours up and cost from Cost Explorer (or the pricing estimate if not yet billed) → `terraform state list` empty; no leftover EBS volumes, ENIs or load balancers; the budget still exists in AWS Budgets; evidence in memory.md
- [ ] **6.6 Docs sync and exit review**
  - [ ] 6.6.1 Re-read deployment.md, architecture.md (deployment view) and D-42..D-50 against the charts, `deploy/gitops/`, Terraform and Makefile; fix whichever is wrong → diff reviewed
  - [ ] 6.6.2 M6 exit review: link evidence, update CHANGELOG.md and memory.md (hook mapping Helm → Argo CD, sync waves, Spot and arm64 notes, EKS cost, teardown order), tag `v0.6.0` (first charts and images in GHCR, first GitOps release on EKS) → all criteria linked, tag exists

---

## 7. M7 — Reliability and v1.0: failure injection, k6 load test, tracing, demo

- [ ] **7.1 Failure injection (test/faults, nightly)**
  - [ ] 7.1.1 Fault scenarios end to end: `verify_5xx`, `settle_timeout`, `settle_lost_response`, slow upstream (demo-merchant `delay_ms` past the gateway timeout) → `TestFaultVerify5xx`, `TestFaultSettleTimeout`, `TestFaultSettleLostResponse`, `TestFaultSlowUpstreamNoSettle`; `make audit` clean after each
  - [ ] 7.1.2 Process-kill suite: for each failpoint in testing.md §5.2, start `agentpayd` with it, purchase, let it die, restart, wait for the reconciler → `TestKillAtEachCrashPoint` (table): every payment terminal, ≤ 1 settlement per nonce, `make audit` clean
  - [ ] 7.1.3 Retry storm: 50 concurrent retries of one idempotency key with random client disconnects → `TestRetryStormNoDuplicateSettlement` (mock settle count per nonce = 1)
  - [ ] 7.1.4 Dependency outages under a purchase loop (compose): Redis stopped for 30 s and NATS stopped for 60 s, then restarted → `TestFaultRedisOutageUnderLoad` (no purchase fails because of Redis, fail-open metric > 0), `TestFaultNatsOutageUnderLoad` (backlog drains, each event delivered once); `make audit` clean
  - [ ] 7.1.5 Pod kills on kind: `make pod-kill` runs a purchase loop and `kubectl delete pod` on `api`, `gateway`, `worker`, `redis`, `nats` and `postgres` in turn → `TestPodKillKind` (every payment terminal, ≤ 1 settlement per nonce, no lost outbox event, `make audit` clean); one manual run on EKS recorded in memory.md
  - [ ] 7.1.6 `nightly.yml` gains the fault suite, kill suite, outage tests, pod-kill on kind and `TestConcurrentReservationsNeverOverspend -count=20` → first full nightly green
- [ ] **7.2 Load test (test/k6)**
  - [ ] 7.2.1 Seed command: 1,000 agents with keys and budgets → `agentpayd seed --agents 1000` completes, `make audit` clean
  - [ ] 7.2.2 k6 profile against the kind install (`values-kind.yaml`, mockfacilitator, zero-delay upstream, rate limit raised so it does not shape the run): 1,000 VUs (one per agent), 100,000 purchases; thresholds on error rate and gateway overhead p95 < 50 ms → `make load` summary JSON committed under `test/k6/results/`; `make audit` clean afterwards
  - [ ] 7.2.3 `agentpay_gateway_overhead_seconds` histogram (request time minus upstream and facilitator time) → `TestOverheadExcludesUpstreamAndFacilitator`; visible on `/metrics`
- [ ] **7.3 Tracing and Grafana (D-34)**
  - [ ] 7.3.1 OTel spans: `purchase`, `policy.evaluate`, `budget.reserve`, `signer.sign`, `facilitator.verify`, `facilitator.settle`, `gateway.upstream`, `outbox.publish`, `consumer.handle` (trace context carried in NATS headers) → `TestPurchaseSpans` with an in-memory exporter
  - [ ] 7.3.2 Prometheus, Tempo and Grafana in compose and as an opt-in kind overlay (local only, D-34), one committed dashboard (payments by state, overhead p95, reconciler queue, outbox lag, Redis fail-open) → imports cleanly, screenshot of one purchase trace linked
- [ ] **7.4 Demo and documentation**
  - [ ] 7.4.1 README: quick start (`make up`), kind and EKS paths (link to deployment.md), demo script (research agent buys the five APIs, dashboard shows it), testnet smoke instructions, known limitations (testnet only, custodial keys, single-node EKS on Spot, D-07 list) → quick start run on a clean clone
  - [ ] 7.4.2 Final docs pass: architecture.md, system-design.md, api-design.md, data-model.md, x402-protocol.md, testing.md, wireframes.md, deployment.md match v1.0; re-run `make testnet-smoke` on the release candidate → diffs reviewed, new tx hash recorded
  - [ ] 7.4.3 Release-candidate demo on EKS: `make eks-up`, release the RC by merging its bump PR (Argo CD syncs the pinned chart version, D-50), run the demo script, `make eks-down` the same day → `argocd app list` at the RC version, tx hash and teardown evidence linked
- [ ] **7.5 M7 exit review and v1.0**
  - [ ] 7.5.1 Link evidence for every M7 exit criterion → linked
  - [ ] 7.5.2 Walk the v1.0 Definition of Done (roadmap §5), every box linked → all checked
  - [ ] 7.5.3 Update CHANGELOG.md (`1.0.0` section) and memory.md (final state, lessons learned) → diff reviewed
  - [ ] 7.5.4 Tag `v1.0.0` (images and chart `1.0.0` published to GHCR) and write GitHub release notes from the CHANGELOG → release page live

---

## post-1.0 (deferred)

Items moved here keep their number and get a one-line reason.

- 3.4.3 Research agent `--agents N` concurrent run → deferred: `TestAgentsIsolated` proves isolation and the 1,000-agent
  k6 seed (7.2.1) exercises many agents; the flag is demo polish.
- 4.3.5 Python example webhook consumer (`test_webhook_consumer.py`) → deferred: the Go consumer tests (4.2.4, 4.3.4)
  cover signature verification and dedupe; this is an example, not a guarantee.
- 7.4.4 Demo GIF or short recording → deferred: the README demo script and the EKS demo evidence (7.4.3) cover v1.0.
- 7.4.5 Article outlines (budget races with one `UPDATE`; persist-before-acting and `UNKNOWN`; x402 V2 from scratch;
  outbox to JetStream) → deferred: writing, not engineering; does not gate any exit criterion.
- Pre-rework 6.4.1 (optional ECS Fargate + RDS + Secrets Manager) → dropped: D-38 is superseded by D-46; section 6 replaces it.
- The `aws_budgets_budget` alarm that used to be listed here as optional is now required by D-46 and is leaf 6.4.5.
- GitOps polish → parked: Argo CD notifications (disabled by D-50), an Ingress for the Argo CD UI (port-forward is
  enough), a PostSync purchase on EKS (it would spend testnet USDC on every sync; `make testnet-smoke` covers EKS), and
  a `Retain` reclaim policy on gp3 (considered in roadmap §4; `Delete` keeps `make eks-down` clean).
- Out of scope by decision (D-07): Kafka, service mesh, Karpenter, Argo CD Image Updater, Argo Rollouts,
  ApplicationSets, Argo CD HA/SSO, NAT gateways, multi-AZ HA, multi-region,
  autoscaling beyond `max 2` nodes, dynamic pricing, `upto` scheme, refunds, fiat, KYC, multi-tenant auth, mainnet.
- Post-1.0 options already named in decisions: AWS KMS signer behind the `Signer` interface (D-21, D-48); External
  Secrets / Secrets Manager (D-48); ECR instead of GHCR if the registry must be private (D-45); RDS via
  `postgres.external.enabled` as the default on EKS (D-47); an ALB Ingress via `ingress.enabled` (D-46).
- Ideas parked so they don't creep in: LLM mode for the research agent with the optional `anthropic` package (D-29;
  scripted mode already proves the payment path), webhook delivery dashboards beyond wireframes §7, per-merchant
  revenue reports, Grafana/Tempo running on EKS (D-34 keeps them local).
