# memory.md

Context and reasoning that isn't obvious from the docs or git history. Newest first.

## Deployment handoff

- The deployment runbook matches the merged Compose, Helm, Terraform and GitOps tooling. It identifies the first live EKS and release acceptance steps and documents a manual teardown.
- Local OCI archives contain AMD64 and ARM64 for the web and backend images. Anonymous GHCR pulls of both pinned 0.6.0 Helm charts returned not found. The repository's Actions pull request setting remains disabled.

## Hosted nightly

- The mock fault suite, both worker SIGKILL cases, and 20 reservation stress repetitions passed in [the hosted nightly](https://github.com/bibekgupta3333/agent-pay-402/actions/runs/46347623696).
- The consumer restart fixture waits through JetStream's 30-second acknowledgment deadline. It still checks the exact committed event IDs and durable creation timestamps.

## Chart and operator walkthrough

- The web container returned 200 for `/livez` and `/readyz` on a read-only root filesystem. Both chart schemas accepted all profiles and rejected planted invalid values.
- The wireframes link the 375 px operator screens. The walkthrough used the local sandbox API and recorded no admin or agent keys.

## Worker and Demo evidence

- Both worker SIGKILL cases passed with real local JetStream. Replay kept one stream message after a publish interruption. Consumer redelivery preserved the original effect and deduplication records.
- The 375 px live Demo passed all four scenarios and displayed the stats-observed settlement. Normal Transactions still reads the unfiltered payment list.
- Rendered EKS workloads fit the documented one-node estimate. The all-app-surge model left 215m CPU and 704 MiB. Actual node capacity remains a personal deployment check.

## Sandbox recovery commands

- `agentpayd relay --republish-since` replays previously acknowledged outbox events with their original ids. In a local broker wipe-and-replay test, all three consumers retained exactly one effect.
- `agentpayd report [YYYY-MM-DD]` compares a completed UTC day's buyer settlements with confirmed sandbox transfers. The exact totals and discrepancies persist together. Unit, local RPC and PostgreSQL fixtures passed. A read-only Base Sepolia report verified the confirmed day against an empty disposable ledger.
## Backend release images

- Buildx compiles the Go binary on the builder architecture with the target GOOS and GOARCH. The final Alpine
  stage stays the default because Compose probes call BusyBox wget. GHCR explicitly selects the distroless stage.
- Local OCI indexes for all three backend commands contained AMD64 and ARM64. On the ARM64 Docker Desktop
  engine, `agentpayd --version` and both service readiness probes passed natively and under AMD64 emulation.
  The default merchant build reached healthy using Compose's wget probe. Live GHCR acceptance is pending.

## Personal deployment and local fault rehearsals

- The tag workflow builds and verifies images and OCI charts before proposing exact GitOps version changes. The first real package publication and version-bump PR are pending.
- Both Terraform roots passed formatting and backend-disabled validation. The local guard rejected a Bamboo profile before invoking the AWS CLI and rejected a stubbed mismatched account.
- All four demo scenarios and the audit passed with Redis down in Compose and after replacing the worker pod in kind. The Helm demo flag enables the mock scenario endpoint and the dashboard at runtime.

## Fault rehearsal and migration compatibility

- Five mock fault scenarios and five SIGKILL recovery cases passed with the race detector. Each crash ended in a terminal state with at most one settlement and a clean audit. The two worker-specific kill hooks are tracked separately.
- Normal integration tests use two disposable JetStream brokers so fixed-name fixtures run alongside the sandbox. The worker refreshes the 7-, 30-, and 90-day dashboard views.
- `/readyz` accepted a schema newer than the binary. The migration checker passed the numbered migrations and rejected planted column drops and renames.

## Sandbox demo

- Demo routes are absent by default and run only with the mock facilitator. Run exclusion and previous-agent tracking live in the API process.
- The Compose CLI and live 375 px browser both passed all four scenarios, and the invariant audit passed. Changing the expected burst result to five settled payments made the CLI fail with four observed.

## Sandbox payment events

- The payment state trigger stores a frozen event with the payment transition. Relay claims commit before publish, and an outbox row is marked only after a JetStream PubAck.
- The consumer effect and processed-event row share a transaction. After that commit the worker can refresh Redis and wake reconciliation.
- A local Compose run settled 50 purchases during a NATS outage. The queue drained after restart, broker and effect counts matched, the dashboard cache refreshed, and the audit passed. The worker exposes the backlog metric.

## Local kind workflow

- `make kind-up`, `make k8s-secrets`, and `make deploy-kind` ran in a fresh namespace on a disposable kind cluster. Helm readiness and the worker audit passed.
- The Secret target copied exactly four keys. Applying the same file again preserved the Kubernetes resource version.

## GitOps manifests

- Kind and EKS pin both OCI charts to 0.6.0. Their root Applications follow main for configuration. Child status gates the platform before the app.
- The lint gate validated six chart profiles and rejected planted wildcard revisions, an invalid Argo CD Boolean, and an invalid Kubernetes Service port. Live Argo CD sync requires the referenced OCI artifacts.

## Live operator dashboard

- The admin token stays in tab memory. Only the two local dashboard origins get admin CORS headers. Actual API calls still require bearer authentication.
- Stats read PostgreSQL and cache successful results for 30 seconds. The future stats consumer can refresh those aggregates early.
- Agent detail uses a repeatable-read transaction for the budget, policy and 20 recent payments. The 375 px browser check used the live sandbox API.

## Settlement reconciliation

- Persist a confirmed-block lower bound before transmitting a signed authorization. The worker polls due unknown payments every ten seconds using `CHAIN_RPC_URL`.
- An `AuthorizationUsed` event is required to settle. An unused authorization can only release its hold after the confirmed block time reaches expiry. The terminal outcome and same-key replay commit together.
- A Compose run lost the response after settlement. The same payment advanced from `UNKNOWN` to `SETTLED`, with one chain event, one settlement journal entry and a clean audit.

## Spending policy

- Check agent status, per-purchase cap, and UTC daily cap in that order inside the reservation transaction.
  A denial writes the payment event but leaves the budget and ledger unchanged.
- Outstanding reservations, unresolved submissions, and settled purchases contribute to daily usage. The daily
  policy is soft under concurrency. The lifetime budget's conditional update is the hard limit.
- Policy denial is durable before the gateway probe. A transaction marker and database trigger fence older binaries from creating policy-free holds while allowing them to settle or release existing holds.
- Planted checks confirmed the tests catch a disabled per-purchase rule and the wrong rule order.
## App Helm chart

- The worker serves probes and metrics on port 8082. Its readiness includes the same minimum schema version check as the API and gateway.
- Fresh kind install and a subsequent upgrade brought all six app deployments to Ready. Each post-install or post-upgrade hook settled one mock purchase. Helm readiness tests and all six audit invariants passed.

## Platform Helm chart

- Verified the default, kind, and EKS profiles with Helm lint and template. External PostgreSQL removes the bundled database and its backup CronJob.
- A disposable kind run checked PostgreSQL, Redis and JetStream readiness. The PostgreSQL backup Job retained seven dumps, and a dump restored a test row into a scratch database.

## Redis guardrails

- The authenticated purchase route runs one Lua token bucket check before claiming an idempotency key. Redis
  failure admits the request and emits a log and counter. PostgreSQL still enforces the spending cap.
- The cache wraps only the rendered catalog list. The buy and seller flows use the catalog's Postgres
  repository directly, so a stale cache cannot set the payment amount.
- The disposable Compose outage test settled 22 purchases with Redis stopped. The capped agent's next purchase
  returned `insufficient_budget`. The catalog and audit remained available.

## Operator shell

- The operator UI uses Next.js and local components. Amount formatting and SVG chart scaling use BigInt.
- The API client accepts the admin token from the caller and maps problem responses to an error with request ID.
  The shell routes are navigation entry points while the live screens are built.
## Purchase runtime and recovery

- M1 purchase claims stay readable during the upgrade. The financial runtime resolves an existing M1 key before
  claiming it in the new table. Payment identity stays unique even after the seven-day reply retention window.
- Prepare and persist the EIP-3009 nonce, payer, and validity before signing. A recovery owner reuses the durable
  preparation or the exact signed header. The validity window is capped at 120 seconds and must have at least
  30 seconds left before submission.
- The worker only recovers expired leases. A durable `SUBMITTED` row becomes `UNKNOWN` without resubmission,
  because a missing response cannot prove that nothing settled.
- Submission verifies and extends the current lease in the same transaction as `SUBMITTED`. The cutover migration
  prevents legacy binaries from starting new purchases, and existing legacy rows remain readable. Drain legacy API
  replicas before applying the migration.
- The gateway keeps each claimed nonce even after a definitive failure. Its nonce-bound settlement-skip marker
  allows the buyer to release the reservation. A replay or used nonce never carries that marker.
- The tagged mock run stopped the API immediately after the `SUBMITTED` commit. The account held 50,000 units
  and had spent zero. After expiring the fixture's processing lease, the worker moved the payment to `UNKNOWN`
  with the same hold. `make audit` passed.

## Durable key retention

- The key repository stores completed JSON replies verbatim and uses lease tokens to prevent a stale owner from
  replacing a newer response. The worker purges expired completed keys at startup and hourly, preserving unresolved
  claims so the buyer can resume their payments.
- Buyer integration must preserve existing M1 purchase claims and inspect the attached payment state before retrying
  any action after a lease expires.

## Financial invariant audit

- The audit uses a read-only repeatable-read snapshot so concurrent commits cannot make budget counters appear
  out of sync with the ledger. It replays payment history through the same pure transition table as the store.
- The command reads `DATABASE_URL` and exits nonzero when it finds a violation or cannot complete the check.
- Audit checks the available ledger balance as well as reserved and spent. The agent-wide reservation check catches
  holds with no associated payment.

## Sandbox replay review

- A signed GET can be redelivered by the HTTP transport after a connection failure. A bare gateway `402` can
  therefore be a replay rejection after the earlier delivery reached the merchant. The API retains the purchase
  claim and records `UNKNOWN` in this case.
- A bounded database context lets the API record an outcome after the caller disconnects. A process crash before the
  write still needs the M2 recovery sweep.
## M2 ledger and payment foundations

- Journal and posting rows reject updates, deletes, and truncation. The deferred PostgreSQL trigger checks each
  entry that receives postings at commit. The Go builder rejects empty journals before persistence.
- Migration `0008` backfills ledger accounts. New agent accounts are created in the same transaction as the agent,
  so a rollback removes both.
- Install agent creation triggers before backfilling accounts and budgets. PostgreSQL holds the table lock until
  commit, so concurrent inserts are covered.
- The payment store checks the expected state and version and appends the transition event atomically. The
  purchase orchestrator still uses the M1 flow until budget and payment wiring lands.
- The `APPROVED` state cannot survive commit. `ApproveAndReserve` keeps both transition events and the budget
  hold in one transaction. If the hold fails, the savepoint restores `CREATED`.
- A database-stamped transaction ID prevents later transactions from appending postings to an existing journal.
  The deferred check on the header also rejects empty entries at commit.

## M1 sandbox acceptance

- The mock Compose stack settled market data in `TestMinimalPurchaseMock`. The same test checks owner-only reads,
  idempotency, and the durable `UNKNOWN` path when the merchant fails.
- `make agent-demo` and the live Python smoke settled news, market data, and sentiment for a total of $0.22. The
  $1.00 planning estimate is local to the client. The backend budget endpoint and spending controls are M2 work.
- `make testnet-smoke` requires an already funded testnet agent and a local Compose stack in public mode.
  The funding and public settlement evidence are pending.

## Facilitator settlement review

- A consumed nonce can follow a successful transfer. Keep that response unresolved until reconciliation.
- A custom HTTP transport can send a request without invoking `httptrace`, so its connection errors cannot prove
  that no request was sent. Local serialization errors occur before transport and can be classified immediately.
- Require concrete `success` and `transaction` fields and reject a failure reason on a success response.
## OpenTelemetry dependency update

- Reapplied #20 under the project owner identity. The Go dependency graph brings in the matching OpenTelemetry API,
  metric, and log modules with the trace bump.
## 2026-11-29 — Base Sepolia faucet setup

- The [faucet runbook](docs/testnet-setup.md) uses the EOA created by the AgentPay admin API. Preserve the local
  Postgres volume so the signer keeps the wallet that receives the faucet USDC. The public facilitator pays gas.
- The runbook's sources were checked without requesting funds. Faucet transfer and balance evidence are pending.

## 2026-11-29 — Purchase API slice

- **Replay before revalidating catalog price.** Hash and canonicalize the request, look up `(agent_id, key)`, compare
  the hash, and return the stored result before reading the catalog. A catalog price change must not turn a retry of
  an already accepted purchase into `price_exceeds_max` or a missing service error.
- **`PENDING` and `UNKNOWN` are different durable states.** The unique `(agent_id, idempotency_key)` row is inserted
  before processing. While the processor is executing, same-key retries get `409 request_in_progress` and
  `Retry-After`; when processing returns without settlement proof, persist `UNKNOWN` and return/replay `202`. A
  settlement persistence error also best-effort marks the row `UNKNOWN` if it is still `PENDING`. Never call the
  processor again for an `UNKNOWN` key. Migration 0006 adds `UNKNOWN` without editing shipped migrations.
- **The default injected processor is a no-op pending fake.** Local API work cannot imply a real USDC transfer. Tests
  inject settled, blocked, and uncertain outcomes to exercise response persistence without contacting a facilitator
  or chain. Production wiring uses the x402 processor, which contacts the seller gateway; the facilitator remains
  behind that gateway.
- **Only an ambiguous signed request becomes `UNKNOWN`.** If challenge retrieval, validation, or signing fails before
  the `PAYMENT-SIGNATURE` request is sent, delete the `PENDING` purchase claim so the same idempotency key can retry.
  Once the signed request is sent, retain `UNKNOWN` and persist any known payer and transaction hash. If settlement is
  confirmed but the paid response body cannot be read or exceeds the limit, keep the purchase `SETTLED` with no body.
- **Request hashing normalizes JSON object key order and whitespace before hashing.** Retries that encode the same
  logical request differently replay; a changed service, request or max amount conflicts.
## 2026-11-29 — Gateway keeps claims after uncertain upstream responses

- `http.Client.Do` can succeed and the merchant action can complete before reading its response fails or exceeds the
  body cap. Retain the payer/nonce claim for that request so a replay cannot execute the action twice. A `Do` error
  is also treated as potentially sent; failures before calling `Do` are safe to release. An explicit non-2xx response
  remains the contract's proof that the paid action did not succeed, so its claim is released.

## 2026-11-29 — Mock facilitator

- **`/_scenario` is guarded by not existing.** It is bound only when `MOCKFAC_SCENARIOS=true` (compose sets it).
  A shared token was the alternative, but a token would have to be distributed to every fault test and the demo
  runner; an env flag keeps deployed mocks (kind/EKS) unswitchable with no secret to manage. The docs used to say
  `POST /_faults`; testing.md §5.1 already said `/_scenario {"name","count"}`, so the other docs now match it.
- **Check and record in one critical section.** `/settle` re-runs the stateless checks, then tests and inserts
  `(payer, nonce)` under one lock; a 50-goroutine test proves only one settle wins. `/verify` writes nothing
  (SPEC §7.1). A rejected settle never records the nonce.
- **The fake tx hash is `keccak256(payer ‖ nonce)`**, so tests can predict it and the M3 receipt lookup can be
  served from the same record without a second map.
- **JSON-RPC errors are HTTP 200** with an `error` object, as nodes do; go-ethereum's `rpc.Client` turns them into
  errors. A call to anything but USDC `authorizationState` is an error, never a made-up `false`, so a reconciler bug
  fails loudly. geth clients may send calldata as `input` instead of `data`; both are read.
- The mock has no balances and no simulation step, so `insufficient_funds` cannot happen in mock mode until a
  scenario scripts it.
## 2026-11-29 — Agents, keys and wallets

- **The agent ID must exist before the wallet key is sealed**: `signer.GenerateKey` uses the agent ID as GCM AAD,
  so `Service.Create` makes the UUIDv7 in Go first, seals the key, then inserts agent, key hash and wallet in one
  `WithTx`. `signer.PostgresKeyStore` takes a `Querier` (pool or `pgx.Tx`) so the wallet commits with its agent
  without a second "PutTx" API.
- **`EncryptedKey.Sealed` is nonce ‖ ciphertext ‖ tag, but `wallets` has separate `encrypted_key` and `key_nonce`
  columns** (data model). The key store splits on write and concatenates on read; `key_version` other than 1 is
  refused instead of being tried with the current master key.
- **Key format follows api-design (`apk_test_` + unpadded base32), not `ap_test_` + base64url** that was floated
  in the task brief; the doc is the source of truth. Only `sha256(whole key)` and a 13-char display prefix are
  stored, matching what `AgentAuth` hashes.
- **Name prefix filter uses `left(name, length($q)) = $q`**, not `LIKE $q || '%'`, so `%` and `_` in `?q=` are
  literal without escaping. Duplicate names are `400 invalid_request` on field `name`: the code catalogue has no
  generic conflict code and `409 version_conflict` means something else.
- **A migration numbered after an unmerged one cannot pass `make all` alone**: the runner refuses version gaps, so
  `0003_agents.sql` was developed on top of the catalog PR's commits and rebased onto main once `0002` merged
  (`git rebase --onto origin/main <last catalog commit>`).
- **`make all ... | tail` hides failures** in a `&&` chain (the pipeline's status is `tail`'s); check `make all`'s
  own exit code before committing.
## 2026-11-29 — Facilitator client and the public facilitator

- **Live `GET https://x402.org/facilitator/supported`, 2026-11-29 22:22 UTC, HTTP 200, no API key** (trimmed below;
  the test fixture `internal/facilitator/testdata/supported_x402org.json` keeps one Solana kind and drops the rest):
  ```json
  {"kinds":[{"x402Version":2,"scheme":"exact","network":"eip155:84532"},
    {"x402Version":2,"scheme":"upto","network":"eip155:84532","extra":{"facilitatorAddress":"0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf"}},
    {"x402Version":2,"scheme":"batch-settlement","network":"eip155:84532"},
    {"x402Version":1,"scheme":"exact","network":"base-sepolia"}, "...solana/algorand/aptos/stellar/hedera/xrpl testnets..."],
   "extensions":["builder-code","eip2612GasSponsoring","erc20ApprovalGasSponsoring"],
   "signers":{"eip155:*":["0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf"], "...":[]}}
  ```
  v2 `exact` on `eip155:84532` is listed, so `https://x402.org/facilitator` is the `FACILITATOR=public` default.
  New since 2026-11-28: `upto` and `batch-settlement` kinds on Base Sepolia (we only use `exact`, D-03).
- **"Not sent" must be proven, not assumed (review of PR #19).** The first version called any error before
  `httptrace.GotConn` "not sent". That is a guess: an error type we never classified (a fake transport, a proxy, an
  HTTP/2 quirk) would have been released. Now `NotSent` is true only when the caller's context was already done, or
  no `GotConn` fired *and* the error is a `*net.OpError` with `Op == "dial"`, a `*net.DNSError` or a TLS handshake
  error (`*tls.CertificateVerificationError`, `tls.RecordHeaderError`, `tls.AlertError`). The `net/http` "TLS
  handshake timeout" error is an unexported type, so it reads as unknown: conservative, costs a reconciler lookup.
- **Unknown must not also match `ErrUnavailable`.** A caller that tests `errors.Is(err, ErrUnavailable)` to mean
  "nothing happened, retry or release" would have released an unknown settle. Settle errors now match exactly one
  of the two; `NotSent(err)` is the one predicate callers use before releasing money.
- **A `SettlementResponse` value is not automatically final.** `success:false` with a tx hash, `settlement_pending`
  or `unexpected_settle_error` may still land; `Definite()` encodes that rule in one place (D-17, D-18).
- **`/settle` 4xx with a parseable `success:false` is a definite rejection; 5xx and 429 are not.** A proxy can answer
  5xx for a facilitator that already broadcast. An unparseable 4xx (e.g. a 404 page from a wrong base URL) is
  unknown too: we cannot read the facilitator's answer, so we cannot claim it said no.
- **httptest gotcha:** a handler that blocks on `r.Context().Done()` without reading the request body never sees the
  client disconnect (the server only watches the connection once the body is consumed), and `srv.Close` then hangs.
  The test `hang` handler drains the body first.
- **Redirects are not followed.** A redirected POST would be resent elsewhere (or turned into a GET); a facilitator
  answer is never a redirect, so 3xx is `ErrBadResponse` (on `/settle`, unknown).

## 2026-11-29 — EIP-712 / signer

- **The x402 doc truncates the spec signature** (`0x2d6a7588...148b571c`). The full value is in
  `x402-foundation/x402` `specs/transports-v2/http.md`; it is now in `internal/evm/testdata/x402_exact_evm_vector.json`
  with the live `DOMAIN_SEPARATOR` and a digest computed once with go-ethereum `apitypes.TypedDataAndHash`
  (`0xf2569928…22e6`). Our hand-rolled hash matches all three, so `apitypes` is not imported at all.
- **`crypto.Sign` returns v ∈ {0,1}; x402 wants 27/28.** `evm.SignDigest` adds 27; `RecoverSigner` only accepts 27/28
  and rejects high-s (the facilitator's `non_canonical_signature`). Domain name is `"USDC"` on Base Sepolia, not
  `"USD Coin"`; a test proves the mainnet name changes the digest and the allowlist refuses it.
- **The signer takes the full request, not an opaque digest.** A `SignAuthorization(ctx, agent, hash)` signature
  could not enforce the D-21 allowlist (network/asset/domain are not recoverable from a hash), so `signer.Request`
  carries network, asset, domain and authorization and the signer hashes it itself. It also refuses an
  authorization whose `from` is not the agent's wallet.
- **Zeroing the private key scalar is not possible portably:** `ecdsa.PrivateKey.D` is deprecated in Go 1.26
  (staticcheck SA1019) and crypto/ecdsa keeps its own internal copy. We clear the byte buffers we own (decrypted
  plaintext, `FromECDSA` output) and drop the key after one signature.
- **Review follow-ups on PR #16.** Importing the root `go-ethereum` package (for `ethereum.CallMsg`) or
  `accounts/abi` drags KZG/consensus packages into the binary; a one-method `RPCCaller` (`*rpc.Client` satisfies
  it) plus a hand-written, bounds-checked ABI string decoder keeps `go list -deps ./internal/... | grep -c kzg` at 0.
  The domain reader must *verify* what it reads (expected domain in, `ErrDomainMismatch` out, never cached) or a
  misconfigured RPC URL (mainnet) silently changes what we sign. Don't hold a cache mutex across an RPC: one hung
  node call would block every signer path; use double-checked caching plus a per-call timeout.
- `go get go-ethereum` bumped some indirect deps of golangci-lint (prometheus client etc.) through MVS; harmless.
## 2026-11-29 — Service catalog

- **`merchants`/`services` live in `0002_catalog`, not `0001_init`.** data-model.md planned them in `0001`, but
  `0001` had already shipped as the `pgcrypto` baseline and an applied file can never change (checksum). Both tables
  and the seed went into one `0002`; data-model's table now numbers later files in merge order (`NNNN_*`), because
  parallel branches (agents, gateway sales) each take the next free number when they merge.
- **`asset` and `pay_to` are lowercase on the wire**, although api-design §2.1 shows the EIP-55 checksummed USDC
  address: lowercase is the canonical form by choice (table CHECKs, wallets, catalog validation); comparisons are
  case-insensitive and EIP-55 checksums are never stored or required.
  Compare addresses case-insensitively when matching a seller's 402 (D-24 `price_mismatch`).
- **A malformed service ID is a 404 without a query.** Passing `not-a-uuid` to `WHERE id = $1` makes Postgres fail
  the cast, which would surface as a 500. `PostgresRepository.Get` checks `IsID` first.
- **The repository re-validates every row** (`Validate` mirrors the CHECKs plus a non-empty upstream URL), so a
  hand-edited row is refused rather than priced. `TestRepositoryRefusesInvalidRow` empties `upstream_url` (the one
  column with no CHECK) to prove it.
- **The compose project is shared by every worktree.** Another session's `make down V=1` took the stack away
  mid-run; if integration tests suddenly get "connection refused", run `make up` again.
## 2026-11-29 — Research agent: the server decides, retry only what was not stored

- **The planner does not judge budget or policy.** A first version skipped items that did not fit the remaining
  budget and stopped after `insufficient_budget`. With $1.00 that skipped the $0.80 premium report as
  `over_budget`, hiding the server's `DENIED per_tx_max` that the demo exists to show (D-22, D-51). Now the planner
  only resolves keys, de-duplicates, reports `not_in_catalog` and orders cheapest first; every item is sent and each
  server answer (D-12 reservation, policy) is reported.
- **Services match on the full gateway path** (`/paid/news`, from `urlsplit(gateway_url).path`). The catalog has
  no slug field; the path is fixed by the seed migration, names and prices may change. `--services news` means
  `/paid/news`.
- **Retry policy vs `retryable`.** `TransportFailure.retryable` is True in the library (semantically the same key is
  the way to ask again, D-15). But the server will only honour `Idempotency-Key` once the idempotency store lands
  (M2); until then a retry after a lost response or a 500 `internal` could be a second payment. So the agent by
  default retries only answers where nothing was stored (`rate_limited`, `request_in_progress`, `not_ready`);
  `--retry-unknown` opts into the rest. Turn it on by default once the server stores keys.
- **A transport give-up is "outcome unknown", not a failure** (D-17): it is reported with its key and counted under
  Pending, never as charged 0.

## 2026-11-29 — Python client: idempotency keys on errors, bool-is-int

- **Every exception the client raises carries `idempotency_key`.** `purchase()` generates the key when the caller
  gives none, so if an error dropped it the caller could only retry with a *new* key, which is a new payment
  (D-15). The dangerous cases are the ones where the outcome is unknown: a timeout, or a reply the client can't use.
  Catching only `httpx.TransportError` missed `DecodingError` and `TooManyRedirects` (both `RequestError`, not
  `TransportError`); review of PR #13 caught it. Catch `httpx.RequestError`.
- **`retryable` comes from the problem `code` only**, never the status: a bare 503 from a proxy with no problem body
  is not marked retryable. Retrying always means the same key.
- **`bool` is a subclass of `int` in Python.** `isinstance(True, int)` is true, so a money check that only tests
  `int` lets `True` through as one atomic unit. `money.py` rejects `bool` explicitly, and `parse_units` takes only
  `str` so a JSON number (`int` or `float`) can never become money. Also use `[0-9]` and `re.fullmatch`, not `\d`
  and `$`: `\d` matches non-ASCII digits that `int()` accepts, and `$` matches before a trailing newline.
## 2026-11-29 — HTTP auth, problems and metrics (M1)

- **Sibling route groups.** `/v1` (agent key) and `/v1/admin` (admin token) are both built from the engine, not
  nested: a `/v1/admin` group under `/v1` would run agent auth first and the admin token would get 403 there.
- **Admin auth never hits the database.** An earlier version looked up a non-admin bearer as an agent key to answer
  403 for "agent key on admin route". That cost one DB query per guessed admin token (cheap brute-force
  amplification) and turned a DB outage into a 500 on the admin login path. Now anything but the admin token is 401,
  with a test asserting zero lookups. The reverse (admin token on agent routes) stays 403: it is a constant-time
  compare in memory.
- **One registry per process.** `app.New` creates one `httpapi.Metrics` on one non-global registry; in `all` mode the
  api and gateway routers share it and differ by the `server` label. Calling `NewMetrics` twice on a registry fails
  (duplicate registration), which is why it is not built per server.
- **`RejectAllKeys` is a placeholder.** Until the agents/api_keys migration lands, every agent key is 401. Replace it
  with the Postgres `LookupByKeyHash` (return `httpapi.ErrUnknownAgentKey` for unknown/revoked keys).
- **Route label = `c.FullPath()`.** It is empty for NoRoute and NoMethod, so those collapse to `unmatched`; raw paths
  would let a scanner create unbounded series.
## 2026-11-29 — Demo merchant, dev Dockerfile, compose app services

- **The runtime image is Alpine for now, not distroless.** Compose healthchecks run inside the container and need a
  client; busybox `wget` is the smallest one. Kubernetes probes are HTTP from the kubelet, so M6 can move to
  distroless (and multi-arch) without losing health checks. Don't add curl or a shell-based entrypoint to it.
- **`mockfacilitator` stays out of compose until it is a real server.** The stub prints its version and exits, so
  `up --wait` would treat it as failed, and a placeholder `/livez` server would just be deleted later. It joins (host
  port 19002) with the mock facilitator task.
- **The merchant's max `delay_ms` (30 s) deliberately exceeds the gateway's 20 s seller timeout**, so tests can make
  the upstream outlast the gateway and prove it answers 502 without settling (D-05). When the gateway gives up, the
  merchant logs 499. Its own shutdown drain is capped at 28 s (D-49), so a request still sleeping is cut off.
- **Only `migrate` builds `agentpay-agentpayd:dev` in compose**; `agentpayd` reuses the tag with `pull_policy: never`.
  Two services with the same `build` + `image` build it twice.

## 2026-11-29 — x402 codec (M1)

- **`encoding/json` matches keys case-insensitively and the last duplicate wins.** `{"value":"1","VALUE":"10000"}`
  decodes as 10000 in Go but may read as 1 in another parser (a facilitator in TypeScript, say): a parser differential
  on the money path. `x402.decode` walks the tokens first and rejects repeated keys anywhere and case variants of
  declared fields (`ErrAmbiguousKey`). Extension payloads stay opaque, so only exact repeats are refused there.
- **The reference seller deep-compares `accepted` with what it advertised** (`FindMatchingRequirements`), and every
  advertised `extra` key must come back. A typed struct that drops unknown keys (a facilitator's `feePayer`, say)
  makes a correct payment fail to match. `PaymentRequirements` and `Extra` keep unknown keys in `Unknown` and
  re-emit them; review of PR #12 caught this.
- **We are stricter than the spec on numeric strings.** The spec only says "decimal string"; the reference parses
  with `big.Int` base 10, which would accept leading zeros. Our codec takes only canonical forms (`money.Amount`,
  `x402.Timestamp`: no leading zeros, no sign, ≤ 18 digits) so every accepted header re-encodes to the same bytes. If
  a real seller ever sends `"010000"`, this is where it breaks.
- **The full spec signature vector is in SPEC §5.2**, not in x402-protocol.md (which elides it as `0x2d6a…571c`); the
  golden payload uses it. The spec's tx hash `0x1234…cdef` is elided upstream too, so the golden uses a made-up one.
- **`payer` is optional in SettlementResponse** per the spec table, even though both spec examples include it.

## 2026-11-29 — Commit granularity and merge strategy

- **User asked for large changes to be broken into multiple logical commits.** Squash-merge (used for M0) collapses
  them, and GitHub's rebase button rewrites every commit with `GitHub <noreply@github.com>` as committer (review of
  PR #11 caught this; all M0 squash commits on `main` already have it). So merges are local fast-forwards:
  `git rebase origin/main && git rebase --exec 'make all' origin/main && git push origin HEAD:main`. CI only tests a
  PR's head, so the `--exec` run is what proves each commit builds on its own.
- **Dependabot PRs break D-40** (the commit author would be the bot). Reapply the bump as our own commit and close
  the bot PR with a link.

## 2026-11-29 — M0 exit (`v0.0.1`)

- **Independent review earned its keep.** Every M0 PR got a reviewer agent that saw only the diff and the binding
  docs. It found: a secrets leak through `fmt` (#4), URL credentials surviving `url.Redacted()` in three forms (#4),
  a money JSON format that could not read back its own negative output and a fuzz test with no oracle (#2), a dev
  master key that would have failed config validation and a lint exemption that broke D-32 (#3), and shutdown/panic
  logging gaps (#5). None were caught by the authors' own tests. Keep reviews independent and adversarial.
- **Squash-merge commits show the GitHub display name** ("Bibek Gupta") with the same email; branch commits carry
  `bibekgupta3333`. Both are the owner's address (D-40).
- **Merge order matters with a stricter linter:** merging the lint PR first made the later PRs fail until they were
  rebased and fixed (gosec G115 in money, G101 in config tests). Land tooling first, then rebase everything.
- **Docs-only commits run the workflow but skip the backend job** (path filters), so the check is green without the
  Go tests running. Before merging, make sure the last *code* commit's backend job is green.

## 2026-11-29 — First docs sync against the code

- **Docs named tests that were never written** (`TestAmountJSONIsString`, `TestReadyzFailsWithoutDB`) and a package
  for code that landed elsewhere (`cmd/agentpayd` modes live in `internal/app`). When a doc cites a test name, grep
  for `func TestX` at the milestone exit; a cited-but-missing test reads like coverage that doesn't exist.
- **`/readyz` bodies are deliberately generic** (`ok`, `not_ready`, `draining`); the failing reason is only logged.
  api-design.md had promised "503 with failed checks", which would leak DB errors to anyone who can reach the probe.
- **Code comment drift left for a code PR:** `infra/compose/docker-compose.yml` still says host ports "sit in the
  5xxxx range"; they are 15432/16379/14222/18222 (docs-only sync, so not touched here).

## 2026-11-29 — CI ports and fail-fast connect

- **Never pick fixed host ports in 32768–60999.** That is Linux's ephemeral range on GitHub runners; outgoing
  connections can already hold a port there, so `docker run -p 55432:5432` intermittently failed with "address
  already in use". All host ports now sit below 32768 (15432, 16379, 14222, 18222).
- **A ping with the caller's context isn't a timeout.** With `context.Background()` a black-holed DB host waited
  for the OS TCP connect timeout (75 s+). `ConnConfig.ConnectTimeout` bounds each dial; the startup ping gets its
  own deadline too.

## 2026-11-29 — Store, migrations, config (PR #4)

- **Secrets need a type, not discipline.** `slog.LogValuer` alone left `fmt.Printf("%+v", cfg)` and panic dumps
  printing the master key; review caught it. `config.Secret` prints `[redacted]` everywhere.
- **URL redaction is more than `url.Redacted()`:** it keeps a bare token in the username slot (NATS/Redis), keeps
  `?password=`/`?sslpassword=` (libpq), and opaque or odd forms (`nats:TOKEN@host`, `nats://to/ken@host`) slip past
  the parser. `RedactURL` masks the whole userinfo, secret-looking query keys and the fragment, and prints nothing
  for anything it can't parse cleanly. Took three review rounds — keep the adversarial test cases.
- **The migration advisory lock must sit on one dedicated connection:** session locks belong to a connection, and a
  pool hands out different ones. Migrations must be contiguous and never applied out of order, otherwise
  `max(version)` readiness can report ready with a hole in the schema.
- **`recover()` doesn't see `runtime.Goexit`** (e.g. `t.FailNow` inside a tx func): `WithTx` uses a `finished` flag
  so the deferred rollback still runs.

## 2026-11-29 — Money wire format (PR #2)

- **One canonical unit string, `^-?(0|[1-9][0-9]{0,17})$`.** Leading zeros, `-0`, escapes like `"\u0035"` and
  19+ digits are rejected so that every accepted body re-marshals byte-for-byte: idempotency hashes the request
  body (D-15), and two spellings of the same amount would hash differently.
- **18 digits, not int64's 19:** keeps every wire value comfortably inside int64 (no edge-of-range parsing) and is
  ~1e12 USDC, far beyond any sandbox amount. `MarshalJSON` refuses anything larger, so encoding stays symmetric.
- **Unmarshal accepts negatives, `Parse*` don't:** ledger postings and reconciliation deltas are signed on the wire;
  request amounts are checked at the boundary with `ParseUnitsPositive`, which also rejects zero.
- **The fuzz test needs an independent oracle** (math/big): round-trip properties alone would pass a bug that is
  consistently wrong in both Parse and Format. Found by review, not by the original tests.

## 2026-11-29 — Gin, module paths, first PR

- **Gin replaces `net/http` routing (D-29), at the user's request.** Gin is the *only* framework allowed: it covers
  routing, middleware and request binding, where it saves real boilerplate. Everything with money semantics stays our
  own code (no ORM, no DI container). The seller gateway still proxies with `httputil.ReverseProxy` inside a Gin
  handler, because Gin has no proxy of its own. Gin's default logger is swapped for slog middleware so logs stay JSON
  with `payment_id`/`request_id`.
- **Module paths follow the repo name** (`github.com/bibekgupta3333/agent-pay-402/apps/backend`, D-39). The plan
  said `…/agentpay`, but a module path that doesn't match the repo breaks `go get` and confuses tooling.
- **Review loop:** every PR gets an independent reviewer agent that sees only the diff and the binding docs, then a
  merge. PR #1's review caught two doc leftovers a self-review missed (a `mux.HandleFunc` example under a Gin claim,
  and an old module path in the layout tree) — keep the reviewer independent.

## 2026-11-29 — Personal AWS account only

- **Never use the Bamboo company AWS accounts** (local profiles `bamboo.prod-au`, `bamboo.develop-au`) for this
  practice project. The machine also has a `default` profile, so the Makefile pins `AWS_PROFILE=agentpay`, refuses
  `bamboo*` profiles and checks the account ID, and Terraform sets `allowed_account_ids` (D-46). A wrong default
  profile is the most likely way to deploy into the wrong account.

## 2026-11-29 — Scope trimmed for learning; demo added

- **The user is building this to learn.** Rule used to cut: keep a feature only if it teaches something no other
  feature teaches. Cut (post-1.0): webhooks (NATS already teaches events), MCP (separate topic), human approvals
  (another state flow), marketplace admin (CRUD), simulator, policy allowlists, k6, OpenTelemetry/Grafana. All infra
  stayed (Postgres, Redis, NATS, Helm, EKS, Argo CD) because each teaches one distinct thing.
- **The demo goes through the real purchase API (D-51).** A demo that calls internal functions directly would prove
  nothing; scenarios use a demo agent's key like any client, so a passing demo is evidence the system works.
  `DEMO_MODE` gates only the runner and its endpoints.
- **Concurrent-burst numbers are chosen so the answer is exact:** 50 × $0.05 against $0.20 must settle exactly 4.
  Any other count is a bug (overspend or lost capacity).
- **On EKS the demo uses the mock facilitator;** the real Base Sepolia payment is shown locally, so the cloud demo
  never depends on faucet funds or public facilitator uptime.

## 2026-11-28 — Real AWS deploy + Argo CD

- **The user will deploy to AWS for real and wants Argo CD.** So: required Budgets alarm, S3 remote state
  (`use_lockfile`, no DynamoDB), IRSA instead of the Pod Identity agent (one less DaemonSet), and CI with **no AWS
  credentials** — CI pushes images and charts to GHCR and opens a version-bump PR; Argo CD pulls (D-37, D-50).
- **Why the chart was split in two (D-44):** Argo CD maps Helm hooks to its own phases and can't tell install from
  upgrade, so the earlier `post-install,pre-upgrade` migrate trick would misbehave. With Postgres/Redis/NATS in an
  `agentpay-platform` chart synced in wave 0, the app chart's migrate Job can be a normal PreSync hook — the database
  always exists first. It also matches how stateful infra and apps release at different speeds.
- **Minimal Argo CD:** dex, notifications and applicationset off; one replica of controller, repo-server, server and
  its own redis; UI by port-forward. Terraform installs Argo CD and the root app; Argo owns everything else except the
  Secret, which comes from SSM Parameter Store via Terraform so nothing secret is ever in git.
- **Teardown order matters:** delete the root Application first (lets PVCs/ALB clean up), then `terraform destroy`,
  or orphaned EBS volumes/ALBs keep billing.

## 2026-11-28 — Scope change: Redis, NATS, EKS + Helm

- **The user asked for Redis, a message queue and EKS with Helm charts and a chart store, at minimum resources.** This
  reverses the earlier D-07 cut. Rule kept from the first plan: **money correctness lives only in Postgres.** Redis
  gets rate limiting and caches (fails open); NATS gets events *after* the outbox commits. If a design ever needs
  Redis or NATS to be right for money to be right, it's wrong.
- **Why NATS JetStream over SQS:** same behaviour in compose, kind and EKS (no LocalStack/ElasticMQ fakes), ~30 MiB,
  official Helm chart, built-in duplicate window keyed by `Nats-Msg-Id` = outbox `event_id`. SQS would cost zero pods
  on AWS but behave differently locally.
- **Why GHCR as the chart store:** charts and images in one free OCI registry, no extra AWS resource; EKS pulls public
  images without credentials. ECR is the swap if it must be private.
- **Minimum-resource EKS shape (D-46):** one `t4g.medium` Spot node (arm64 → images must be multi-arch), public
  subnets with no NAT gateway (~USD 32/month saved), no load balancer by default, in-cluster Postgres on gp3 (D-47).
  The EKS control plane is the unavoidable cost while the cluster exists, so `make eks-down` after each demo.
- **Interpretation to confirm with the user:** "helm stores" was read as an OCI Helm chart registry (D-45).
- **Own templates for Redis/Postgres, official chart only for NATS:** avoids pulling a large third-party chart and its
  image catalog for two single-pod components.

## 2026-11-28 — Planning phase

- **Scope was cut on purpose.** The original pitch listed Redis, SQS/EventBridge, ECS Fargate, KMS and twelve
  modules. For a one-person learning project that becomes infrastructure plumbing instead of payment engineering.
  Postgres covers idempotency (rows), budget races (one conditional `UPDATE`, D-12) and events (transactional outbox,
  D-25). AWS is an optional M6 stretch (D-38). See the verdict table in `docs/investigation.md` §4.
- **The nonce is the chain-level idempotency key (D-16).** Generate one random 32-byte EIP-3009 nonce per payment,
  store it *before* signing, and re-send the same signed authorization on every retry. The USDC contract executes an
  authorization at most once, so a double charge is impossible even if our DB is wrong. Don't derive the nonce from
  the payment ID with a hash unless the derivation is documented and collision-free per payer; random + stored is
  simpler.
- **`authorizationState(payer, nonce)` resolves `UNKNOWN` (D-18).** With a short `validBefore` (D-19, 120 s), an
  unused authorization past its window can never execute, so `FAILED` + release is safe. Before expiry, wait; never
  release on a guess (D-17).
- **x402 research gotchas (verified live 2026-11-28, see `docs/x402-protocol.md`):** Base Sepolia USDC's EIP-712
  domain name is `"USDC"` (mainnet is `"USD Coin"`), version `"2"`. `authorizationState` also returns `true` for a
  *canceled* nonce, so confirm settlement with the `AuthorizationUsed` event or the stored tx receipt.
  `https://sepolia.base.org` caps `eth_getLogs` at 200 blocks — keep the tx hash from every settle response.
  The reference facilitator requires an exact amount match and `validBefore ≥ now + 6 s`. `x402.org/facilitator`
  supports v2 `exact` on `eip155:84532` with no API key.
- **The seller settles only after the upstream succeeds (D-05)** so a buyer isn't charged for a 500. The cost: the
  seller does the work before it is paid. Fine for cheap, fixed-price calls; revisit for expensive ones.
- **Why custodial keys in the sandbox (D-21):** the policy engine must sit in the signing path, otherwise an agent
  holding its own key can bypass every limit. Keys are testnet-only and AES-GCM-encrypted; KMS slots in behind
  `Signer` later.
- **422, not 402, for business denials** (insufficient budget, policy). 402 is reserved for the x402 protocol so a
  client never confuses "you must pay" with "you may not pay".
- **raftkv lessons applied from day one:** plan real-process crash tests for the glue (not just pure-core unit tests),
  give every safety check a planted failure, prove each injected fault actually happened, and re-read docs against
  code at every milestone exit.
- **Open:** which public facilitator supports `eip155:84532` without auth (validate in M1, WBS 1.x); license (D-41).
# 2026-11-29: Keep internal gateway calls separate from public payment URLs

The purchase processor runs inside `agentpayd`, so `GATEWAY_PUBLIC_URL` (for example, `http://localhost:18081`
from the host) cannot also be used for internal calls. `GATEWAY_INTERNAL_URL` is configured independently; Compose
points it at the `agentpayd` service, and Kubernetes can point it at the gateway Service. This keeps catalog URLs
usable by the Python agent while letting the API reach the gateway within the stack.

The gateway must claim `(payer, nonce)` durably before verification or an upstream call. A Postgres unique constraint
closes both the concurrent-request race and the restart/multiple-instance gap. Keep the row after a 2xx upstream result,
including an unknown settlement; delete it only when the request is known not to have returned a successful resource.
If Postgres cannot establish the claim, fail closed before forwarding.

# 2026-11-29: Wire the purchase path and persist gateway replay claims

`agentpayd api` and `agentpayd all` now build `purchase.X402Processor` with the Postgres-backed encrypted signer and
`GATEWAY_INTERNAL_URL`. The buyer makes the x402 V2 request through the internal gateway service. Migration
`0007_gateway_nonce_claims.sql` stores normalized `(payer, nonce)` pairs under a primary key so concurrent replicas
and process restarts reject replay before upstream forwarding. Settlement responses reject malformed nonempty
transaction hashes before those values can be stored on an `UNKNOWN` purchase. Before verification, the gateway
also requires the optional x402 V2 `resource.url` to match the canonical public URL of the requested path and query.
Once a request may have reached the merchant, keep its payer/nonce claim even if the merchant returns non-2xx or
the response cannot be read; that response can follow a partial side effect. Map upstream non-2xx to 502 so the buyer
cannot mistake an upstream 402 for a gateway rejection before forwarding; it records `UNKNOWN` without retrying.
