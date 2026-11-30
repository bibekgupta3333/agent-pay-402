# Changelog

All notable changes to this project are documented here.
Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versioning: [SemVer](https://semver.org/).

## [Unreleased]

### Fixed

- Wire the Helm demo setting through to the website and the internal mock facilitator.

- Refresh all three dashboard time ranges after worker events and give broker integration tests isolated JetStream accounts.

- Preserve the purchase claim on ambiguous replies after a signed request and persist its outcome after client
  disconnects. Paid gateway responses use `Cache-Control: no-store`.
- Keep settlements with a consumed nonce unresolved for reconciliation. Reject malformed settlement responses and
  require evidence from the built-in HTTP transport before treating connection errors as proof of no submission.

### Added

- Add named web health endpoints and link the live operator walkthrough.

- Verify worker crash recovery, show stats-observed events in the Demo feed, and check the one-node Helm resource budget.

- Add operator commands to replay retained payment events and report daily sandbox reconciliation.
- Build multi-arch backend releases on distroless nonroot. Local Compose builds use Alpine for health checks.

- Add the personal EKS Terraform source, local Argo CD bootstrap, and a tag-driven GHCR release workflow.

- Add the payment fault and crash suite, nightly job, and forward migration compatibility checks.

- Add the opt-in mock sandbox demo with four payment scenarios, pass/fail checks, a dashboard, and a CLI and CI smoke run.

- Publish sandbox payment outcomes from a transactional outbox to NATS JetStream. Durable worker consumers refresh stats, wake reconciliation and record delivery outcomes.

- Add repeatable local kind targets to build and load images, apply the sandbox Secret, and install both Helm releases.

- Add pinned Argo CD Applications for kind and EKS and strict chart and GitOps validation in CI.

- Connect the sandbox operator dashboard to agent, budget, payment history, ledger, and statistics APIs.

- Resolve ambiguous sandbox settlements using confirmed Base Sepolia authorization evidence. The local mock exercises the same reconciliation path.

- Enforce sandbox spending policy before reservation. Admins can read and replace an agent's purchase and daily caps.
- Add the app Helm chart, non-root standalone web image, worker health listener, migration hooks and sandbox payment smoke job.

- Add a Helm chart for sandbox PostgreSQL and Redis, pinned NATS JetStream, and rotating PostgreSQL dumps.

- Add Redis purchase throttling and a 60-second cache for the agent's catalog list. During a Redis outage, the
  gateway and Postgres budget continue to enforce purchases.
- Add the Next.js operator shell, shared status and money components, and charts for sandbox data.
- Use the payment state machine and ledger for new buyer purchases. Persist the authorization before signing and
  submission, recover expired processing leases, and expose budget reading and funding.
- `agentpayd audit` and `make audit` report ledger, budget, settlement, and payment-history violations.
- Add the append-only double-entry journal, balanced posting builders, and the pure payment transition table.
  PostgreSQL checks entry balance at commit and provisions ledger accounts when an agent is created.
- Store budget counters and payment records. Update each payment state and append its history in one transaction.
- Fund, reserve, settle, and release budgets with matching journal entries. Record approval and the reservation hold
  in one transaction. Add opt-in mock facilitator failure scenarios for recovery exercises.
- Verify the local mock purchase through Compose and run the Python research demo with an explicit planning estimate.
  Add an opt-in Base Sepolia smoke command for an agent already funded with faucet USDC.
- Base Sepolia faucet runbook for creating an AgentPay payer, requesting testnet USDC, and verifying its balance.

- `GATEWAY_INTERNAL_URL` separates API-to-gateway traffic from public service URLs, allowing the purchase processor
  to call the gateway through the container or Kubernetes network.
- Seller gateway claims each `(payer, nonce)` durably before verification and rejects concurrent or completed replays
  before forwarding a second paid API request, including after restarts and across gateway instances. Migration
  `0007_gateway_nonce_claims.sql` backs the uniqueness constraint; API mode now wires the encrypted signer and
  Base Sepolia x402 purchase processor to the internal gateway URL. The gateway binds the signed x402 resource URL
  to the requested service, maps upstream non-2xx responses to 502, and retains the nonce after any upstream response
  that could follow a side effect.

- Agent purchase API slice (`POST /v1/purchases`, `GET /v1/purchases/{id}`): authenticated agent ownership,
  Postgres idempotency claims stored with purchases, same-body replay before catalog/price checks, conflict rejection,
  and an injectable processor. `PENDING` marks active processing (`409 request_in_progress` + `Retry-After` on
  replay); uncertain completion is persisted as `UNKNOWN` and returns/replays `202` without invoking the processor
  again. Migration `0006_purchase_unknown.sql` enforces the states.
- Base Sepolia sandbox buyer now calls the internal seller gateway, validates x402 V2 requirements, signs one
  EIP-3009 authorization with the agent's encrypted wallet, and sends one signed retry. It records a purchase as
  settled only after validating `PAYMENT-RESPONSE`; uncertain outcomes retain known payer/transaction details, while
  failures before a signed request is sent release the idempotency claim for a safe retry. Malformed transaction
  hashes are rejected for failed settlement responses as well.
- `cmd/mockfacilitator` and `internal/mockfac` (D-04, D-35): a Gin mock x402 facilitator on `MOCKFAC_ADDR` (`:9002`).
  `/supported` lists v2 `exact` on `eip155:84532`; `/verify` runs the real checks (x402 shape, `Match`: exact amount,
  recipient, window with the 6 s margin; the Base Sepolia USDC EIP-712 domain; the signature recovering to
  `authorization.from`; nonce unused) on an injected clock and answers with the reference reason codes; `/settle`
  re-verifies and records `(payer, nonce)` in one critical section, so a reused authorization fails with
  `invalid_exact_evm_nonce_already_used` like the USDC contract, with a deterministic fake tx hash
  `keccak256(payer ‖ nonce)`. `POST /_scenario` (only `ok` so far) is bound only with `MOCKFAC_SCENARIOS=true`.
  `POST /rpc` is the fake chain view: `eth_call` of USDC `authorizationState` and `eth_chainId` from the same record
  (receipts and blocks come with the reconciler). `x402.CheckPayload`/`CheckRequirements` are exported for JSON
  bodies. Compose now runs `mockfacilitator` on host port 19002 with scenarios enabled.
- Agents (D-20, D-21): migration `0003_agents.sql` (`agents`, `agent_api_keys` with the SHA-256 key hash, `wallets`
  with AES-GCM ciphertext and nonce, `forbid_mutation()`); `internal/agent` creates an agent, its `apk_test_` key
  and its encrypted wallet in one transaction and shows the key once (redacted in every fmt/JSON/slog path);
  `POST/GET /v1/admin/agents`, `GET/PATCH /v1/admin/agents/{id}` (cursor pagination, status and name-prefix
  filters, pause/resume with optional `If-Match`); `signer.PostgresKeyStore` on a pool or a transaction;
  `internal/ids` (stdlib UUIDv7). `agentpayd` now authenticates agent keys from Postgres instead of rejecting
  them all. Budgets and policies join the agent in M2/M3. Names are unique ignoring case, `?q=` must be clean
  UTF-8, trailing JSON is refused, and a PATCH to the current status keeps the version.
- `internal/evm` and `internal/signer` (D-16, D-19, D-21): EIP-712 domain and EIP-3009 `TransferWithAuthorization`
  digest hand-rolled on go-ethereum `crypto` (golden vector: live Base Sepolia `DOMAIN_SEPARATOR` and the x402 spec
  signature recovering to its payer), signature recovery (v 27/28, low-s), a cached RPC `DomainReader`, pure
  `BuildAuthorization` and `NewNonce`; a `Signer` interface with `EncryptedSigner` (per-agent keys sealed with
  AES-256-GCM, agent ID as AAD, redacted in every fmt/slog path), an in-memory `KeyStore`, and the Base Sepolia USDC
  signing allowlist. The signer validates every authorization before loading a key; the domain reader verifies the
  on-chain domain against the expected one, bounds each RPC with a 5 s timeout, never holds its cache lock across
  a call, and decodes the ABI string by hand (no `accounts/abi`/`ethclient`, so no KZG packages in the build);
  empty agent IDs are refused and seller strings in refusal logs are capped. New dependency:
  `github.com/ethereum/go-ethereum` v1.17.10 (crypto/hexutil only; `rpc.Client` at wiring time, D-29).
- Service catalog (D-24): migration `0002_catalog` creates `merchants` and `services` and seeds the five demo
  services at fixed IDs (market data `50000`, fundamentals `100000`, news `20000`, sentiment `150000`, premium report
  `800000` atomic units; Base Sepolia USDC; placeholder `pay_to`); `internal/catalog` with a validated `Service` value,
  a read-only Postgres repository and `GET /v1/services`, `GET /v1/services/{id}` (agent key, no upstream URL) and
  `GET /v1/admin/services` (adds `gateway_path`, `upstream_url`); new `GATEWAY_PUBLIC_URL` (default
  `http://localhost:8081`) is the base of each `gateway_url`.
- Python research agent (`agentpay.research_agent`, `make agent-demo`): resolves the wanted services by gateway path
  (pure `choose_services`, cheapest first), sends every item with its own `Idempotency-Key` and the catalog price as
  `max_amount`, and reports each server answer, so budget (D-12) and policy (D-22, e.g. `DENIED per_tx_max` on the
  premium report) are decided by the server. Only answers where nothing was stored are retried, always with the same
  key (D-15); `--retry-unknown` opts into retrying lost responses and `internal` once the server stores keys. A lost
  response is reported as outcome unknown and counted under Pending (D-17). The report shows per-item status, total
  spent and remaining budget in int units (D-08); the API key comes from `AGENTPAY_API_KEY` and is never printed.
  `TransportFailure` is now `retryable` in the client.
- `internal/facilitator` (D-04, D-17): the `Facilitator` interface (`Verify`, `Settle`, `Supported`) and `HTTPClient`
  with per-call deadlines (verify 10 s, settle 20 s, supported 5 s), a 64 KiB response cap, no redirects and strict
  JSON (new `x402.DecodeJSON`, now also used for the mock facilitator's request bodies, and `x402.ParseSettlement`).
  Facilitator answers are values, and `SettlementResponse.Definite()` says whether a failure is final (no tx hash, not `settlement_pending` /
  `unexpected_settle_error`). A `/settle` error is either `NotSent(err)` (with `ErrUnavailable`: caller context already
  done, or a dial/DNS/TLS-handshake failure before any connection) or `ErrOutcomeUnknown` (never also
  `ErrUnavailable`; keeps `ErrTimeout`/`ErrCanceled`), so only `NotSent` may release money (D-17). A success with
  another payer or amount is refused. Logs carry only a signature prefix. `FACILITATOR_URL` config with
  defaults `http://mockfacilitator:9002` (mock) and the live-validated `https://x402.org/facilitator` (public, https
  only).
- Python `agentpay` client (`apps/agent`, D-29): `AgentPayClient` for services, budget and purchases with frozen
  value objects and int atomic-unit money parsed strictly (D-08), a generated `Idempotency-Key` that is returned on
  results and errors for safe retries (D-15), problem+json codes mapped to typed exceptions (D-33), and a redacted
  API key (D-20); `make agent-venv agent-fmt agent-lint agent-test`, and the PR workflow's Python job now runs
  `ruff check`, `ruff format --check` and `pytest`.
- Python client errors: `PriceExceedsMax`, and `ApiError.retryable` derived from the problem code (`not_ready`,
  `internal`, `request_in_progress`, `rate_limited` retry with the same key; everything else is final). Every
  httpx request error, including decoding and redirect errors, now carries the `Idempotency-Key`, and a payment with
  a zero or negative amount is rejected as a protocol error.
- `internal/httpapi` (D-20, D-33, D-34): the full api-design error-code catalogue as Go values and a typed
  `*httpapi.Error` turned into problem+json (`type` URI, `instance`, `request_id`, no internal text on 500s) by one
  middleware; agent-key auth (SHA-256 lookup through an injected `AgentKeyLookup`) and constant-time admin-token
  auth on sibling `/v1` and `/v1/admin` groups (401 `unauthenticated` with `WWW-Authenticate: Bearer`; the admin
  token on agent routes is 403 `forbidden`; admin auth never queries agent keys); 405s carry `Allow`; Prometheus `/metrics` with `agentpay_http_requests_total` and `agentpay_http_request_duration_seconds` labelled by Gin route
  template, on a non-global registry shared by the api and gateway servers. Agent keys are all rejected until the
  agents migration brings the Postgres lookup.
- `internal/x402` (D-03): x402 V2 wire types (`PaymentRequired`, `PaymentRequirements`, `PaymentPayload`,
  `SettlementResponse`) with `money.Amount` amounts and a strict string `Timestamp`; base64 JSON codec for
  `PAYMENT-REQUIRED`, `PAYMENT-SIGNATURE` and `PAYMENT-RESPONSE` that rejects any version but 2, any scheme but `exact`,
  any network but `eip155:84532`, unexpected assets and repeated or case-variant JSON keys with typed errors, skips
  `accepts` entries we cannot pay, and round-trips unknown keys so `accepted` echoes as advertised (golden files, fuzz
  test); and pure `Match(req, payload, now)` for amount, recipient, asset, network, scheme, `maxTimeoutSeconds`, the
  whole `extra` and the validity window (at least 6 s left as the reference facilitator requires, at most
  `maxTimeoutSeconds` + 5 s, D-19).
- `demo-merchant` (D-24): five upstream APIs (`/market-data`, `/fundamentals`, `/news`, `/sentiment`,
  `/premium-report`) with canned JSON derived deterministically from `?ticker=`, `?delay_ms=` (≤ 30000) and
  `?fail=1` test knobs, `/livez`/`/readyz` and graceful shutdown; dev `apps/backend/Dockerfile` (one image per
  `--build-arg CMD=`, version ldflags, non-root Alpine runtime) with `.dockerignore`; compose app services (D-36):
  one-shot `migrate`, `agentpayd all` (healthy via `/readyz`, host ports 18080 api / 18081 gateway) and
  `demo-merchant` (19001); `make up` builds the images and waits until all are healthy. `mockfacilitator` joins
  compose once it serves HTTP.

### Changed

- Update indirect OpenTelemetry Go API modules to 1.47.0, including the trace dependency tracked in #20.
- Gateway retains a payer/nonce claim when the upstream request may have reached the merchant but its response cannot
  be read (including oversized or interrupted bodies). Explicit non-2xx responses still release the claim.

- D-36: the row now lists the M1 compose app services and their host ports (18080 api, 18081 gateway, 19001
  demo-merchant; `mockfacilitator` once it serves HTTP); architecture §5.1 updated to match.
- D-40: large changes are split into logical commits; PRs merge by fast-forwarding `main` locally (no GitHub
  squash/rebase buttons) so author and committer stay the owner; bot PRs are reapplied as owner commits.

### Security

- Bump `github.com/quic-go/quic-go` to 0.59.1 (indirect, via Gin).

## [0.0.1] - 2026-11-29

First milestone (M0): the planning docs, the monorepo, tooling and CI, the local stack (Postgres, Redis, NATS), the
money type, storage and migrations, config, and the `agentpayd` run modes. Everything listed below shipped in this tag.

### Added

- `agentpayd` run modes (D-01): `api`, `gateway`, `worker`, `all`, `migrate`, `--version`, `--help`; Gin servers
  (D-29) with request IDs, slog request logs and a slog recovery returning problem+json; `/livez`, and `/readyz` that
  is ready only when the schema is at least the binary's version (D-44); graceful SIGTERM shutdown within the 32 s
  grace period (D-49).
- Storage and config: pgx pool with `WithTx` (rolls back on error, panic and `Goexit`), our own embedded migration
  runner (contiguous versions, checksums, advisory lock, out-of-order refusal, `SchemaVersion` for readiness, D-29,
  D-44), `internal/clock` (`System`, `Fake`, D-32), and `internal/config` with a `Secret` type and URL redaction so
  secrets never print, mainnet refused (D-06); `infra/compose/.env.example`.
- Tooling: root `Makefile` (`help all fmt fmt-check vet lint test test-integration race build up down migrate audit
  clean`), golangci-lint v2 pinned as a Go tool with a ban on `time.Now/Since/Until` outside `internal/clock`
  (D-32), docker compose stack with Postgres 16, Redis 7 (no persistence) and NATS JetStream (D-36), and a PR
  workflow with per-app path filters and SHA-pinned actions (D-37).
- `internal/money` (D-08): `Amount` in atomic USDC units with overflow-checked `Add`/`Sub`/`Neg`/`Sum`, canonical
  unit strings, signed JSON for ledger amounts, positive-only parsers for request boundaries, and fuzz tests against
  a `math/big` oracle.
- Monorepo skeleton (D-52): Go module `apps/backend` with a documented package per module, stub mains for
  `agentpayd`, `demo-merchant` and `mockfacilitator`, build version stamping, a `test/` module joined by `go.work`,
  placeholders for `apps/agent`, `apps/web` and `infra/`; Apache-2.0 `LICENSE` (D-41); PR template.

### Docs

- Synced the design docs with the code on `main` after the first milestone: repository layout, Make targets
  (planned ones marked "added in M<n>"), compose images and host ports, config env vars, `agentpayd` modes, exit
  codes and `/livez`/`/readyz`, the package table, and the M0 unit-test rows. D-36's row gains a status note (M0
  ships Postgres, Redis and NATS; app services in M1, dashboard in M5); the decision itself is unchanged.

### Fixed

- Flaky CI port binds: host ports for Postgres, Redis, NATS and NATS monitoring move out of the Linux ephemeral
  range (32768–60999) to 15432, 16379, 14222 and 18222 in compose, the PR workflow, Makefile and config defaults.
- `store.NewPool` fails fast: 10 s connect timeout (a shorter `connect_timeout` in the URL is kept) and a 10 s
  bound on the startup ping, so a black-holed database host no longer hangs startup for 75 s or more.
- Docs: shutdown step 2 deadline is 20 s (D-49); readiness probe example sets `timeoutSeconds: 3`, above the 2 s
  server-side `/readyz` check.

### Changed

- D-29: Gin is the HTTP framework for all Go servers (routing, middleware, binding); everything else stays stdlib.
- D-39: Go module paths follow the GitHub repo: `github.com/bibekgupta3333/agent-pay-402/{apps/backend,test}`.
- D-40: no WBS IDs in commit messages or PR titles.
- D-41: license decided, Apache-2.0.

- D-46: personal AWS account only, never a company account; `AWS_PROFILE=agentpay`, Makefile account/profile guard,
  Terraform `allowed_account_ids`.

- Charts are listed on Artifact Hub (discovery) while GHCR stays the OCI store (D-45); WBS 6.2.6.

- Repository layout (D-52): monorepo with `apps/{backend,agent,web}` and top-level `infra/` (was `deploy/`),
  `test/` (black-box Go module joined by `go.work`) and `docs/`; one root `Makefile`; CI path filters per app.

- Scope trimmed for a learning v1 (2026-11-29): removed human approvals (D-23), webhooks (D-26), MCP server (D-27),
  marketplace admin (D-24 is now a seeded read-only catalog), policy allowlists/threshold (D-22), tracing/Grafana
  (D-34) and k6. Dashboard reduced to Overview, Agents, Transactions and a new Demo screen (D-28).
- Added D-51 Demo: sandbox-only demo runner with four scenarios (research-agent, duplicate-retry, concurrent-burst,
  settlement-timeout), demo admin endpoints, a Demo screen, `make demo`, and `docs/demo.md`. Plan is now ~6.5 weeks.

- Deployment target is a real AWS account with **Argo CD GitOps** (D-50): Terraform bootstraps a minimal Argo CD
  and an app-of-apps; the Helm chart is split into `agentpay-platform` (Postgres, Redis, NATS) and `agentpay` (app)
  so migrations run as a normal PreSync hook (D-44); secrets come from SSM Parameter Store (D-48); releases are
  version-bump PRs and CI holds no AWS credentials (D-37); required AWS Budgets alarm and S3 remote state (D-46).
  M6 is now 1.5 weeks.

- Scope: Redis (rate limits, caches; never money state), NATS JetStream fed by the outbox, one image with three
  modes (`api`, `gateway`, `worker`), an umbrella Helm chart published to an OCI store on GHCR, and a minimal EKS
  cluster via Terraform (1 × t4g.medium Spot, no NAT). New decisions D-42..D-49 (incl. worker singleton + pod lifecycle); D-01, D-07, D-12, D-25, D-26,
  D-29, D-34..D-37 revised; D-38 (ECS) superseded. Milestones now M0–M7 (M6 Kubernetes, M7 reliability and v1.0).
- New `docs/deployment.md`; architecture, system design, API, data model, testing, roadmap and WBS updated to match.

### Docs

- Planning phase: initial investigation and analysis (`docs/investigation.md`), binding design decisions D-01..D-41
  and milestones M0–M6 (`docs/design-decisions.md`), architecture, system design (payment state machine, crash
  matrix, reconciliation), API design, data model, x402 V2 protocol notes, coding standards (70 % OOP / 30 %
  functional, own-framework rule), testing strategy, implementation roadmap, `WBS.md`, and dashboard wireframes
  (`docs/wireframes.md`, `docs/wireframes/index.html`).
- Cross-doc review folded back into the decisions: approve+reserve in one transaction and `abandon`
  (D-13), settle failures go to `UNKNOWN` (D-17), stored authorization window (D-19), `chain:inbound` counter-account
  (D-10), withheld body on settle failure / rule G-1 (D-05), in-flight idempotency `409` (D-15), x402 gotchas
  (USDC domain name, canceled nonces, `eth_getLogs` limit) in D-18/D-21.
- Project hygiene: `Agent.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `memory.md`, this changelog.

[Unreleased]: https://github.com/bibekgupta3333/agent-pay-402/compare/v0.0.1...HEAD
[0.0.1]: https://github.com/bibekgupta3333/agent-pay-402/releases/tag/v0.0.1
