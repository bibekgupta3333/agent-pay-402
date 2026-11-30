# Testing

Status: **Planned** (nothing is built yet). This document says how AgentPay is tested and how we show that money is
safe. It expands **D-35** (testing) and **D-37** (CI) from [design-decisions.md](design-decisions.md), which is
binding. Milestones and exit criteria are in [implementation-roadmap.md](implementation-roadmap.md); the task list is
[WBS.md](../WBS.md); how the charts, kind, Argo CD and EKS are run is in [deployment.md](deployment.md).

AgentPay is a learning project. The goal of testing is not coverage numbers; it is evidence for five promises:

1. **No overspend.** An agent never spends more than its budget, even with 1,000 requests at once (D-12).
2. **No double payment.** A retried request never settles twice (D-15, D-16).
3. **No lost money.** The ledger always balances and matches the budget counters (D-09, D-11).
4. **No guessing.** A crash or timeout leaves a payment in a known state that is resumed or reconciled, never released
   on a guess (D-14, D-17, D-18).
5. **Infrastructure can fail without touching money.** Redis down never blocks or corrupts a purchase; NATS down
   never loses or duplicates an event; a killed pod behaves like a crash (D-42, D-43, D-44).

The four demo scenarios (§10, D-51) show these promises live and double as an end-to-end smoke test on every PR. Load
testing (k6), tracing, webhooks, MCP and approvals were removed from v1 on 2026-11-29 (D-07), so they have no tests
here.

---

## 1. Principles

1. **Pure code gets table tests; I/O code gets real dependencies.** The ~30 % functional core (D-30) has no I/O and no
   clock, so it is tested with tables and golden files. Repositories and orchestrators are tested against real
   Postgres, Redis and NATS (compose services), not mocks of SQL or of the broker. Unit tests of callers use the
   in-memory fakes behind `ratelimit.Limiter`, `cache.Cache` and the events publisher (D-42).
2. **Time is injected.** Code takes a `clock.Clock` and pure functions take `now` (D-32). Tests never sleep to wait for
   a timeout; they advance a fake clock.
3. **Every safety check must be able to fail.** Each one has a planted failure that proves the test catches the bug it
   exists for (§7). A test that cannot go red proves nothing.
4. **Invariants after everything.** `make audit` (§6) runs after the integration suite, every fault test, the kill
   suite and every `make demo` run. A green test with a dirty audit is a red test.
5. **Never retry a red safety test until it is green.** A failed concurrency, fault or audit check is a bug until
   proven otherwise.
6. **Testnet is for evidence, not for testing.** Every automated test runs against `mockfacilitator`. The real chain is
   touched only by the manual smoke test and the daily report (§11).
7. **Kill the dependency, not a mock of it.** Outage tests stop the real Redis or NATS container (or delete the real
   pod) and assert on the money invariants afterwards (§5.3, §5.5).

---

## 2. Test pyramid

```mermaid
flowchart TB
    U["Unit (pure, table-driven, golden files, fuzz seeds)<br/>money · x402 · state machine · policy · ledger builders · demo checks"]
    I["Integration (real Postgres, Redis, NATS via compose, build tag integration)<br/>store · migrations · ledger · budgets · idempotency · orchestrator · API · limiter · outbox relay · consumers"]
    C["Concurrency<br/>1,000-goroutine reservation · same-key idempotency · relay claims"]
    F["Fault injection<br/>mockfacilitator scenarios · failpoint process kills · Redis/NATS outages"]
    D["Demo scenarios (make demo, D-51)<br/>research-agent · duplicate-retry · concurrent-burst · settlement-timeout"]
    K["Kubernetes and GitOps<br/>helm lint · kubeconform · helm test · kind smoke · Argo CD wave order · drift · rollback · PostSync smoke"]
    A["Invariant audit (make audit, INV-1..INV-6)"]
    L["Testnet smoke (manual) · live failures on demo day (manual)"]
    U --> I --> C --> F --> D --> K --> L
    A -.-> D
    A -.-> I
    A -.-> C
    A -.-> F
    A -.-> K
    A -.-> L
```

| Layer | Location | What it covers | Runs |
|---|---|---|---|
| Unit | `internal/**/*_test.go` | Pure functions and small structs with fakes | Every PR, `-race` |
| Integration | `internal/**/*_integration_test.go`, `//go:build integration` | Real Postgres, Redis and NATS: migrations, ledger, budgets, payments, idempotency, rate limiter, caches, outbox relay, JetStream consumers, HTTP API | Every PR (Postgres, Redis, NATS services) |
| Concurrency | `test/concurrency/` (`integration` tag) | D-12 reservation, D-15 same-key, D-25 `SKIP LOCKED` | Every PR; `-count=20` nightly |
| Dependency outage | `test/outage/` (`integration` tag) | Redis or NATS container stopped and restarted mid-test (§5.3) | Every PR and nightly (single-outage tests) |
| Fault | `test/faults/` (`integration` tag) | `mockfacilitator` scenarios, slow upstream, retry storm | Nightly; short subset on PR |
| Demo | `internal/demo/*_test.go` (`integration` tag) and `make demo` | The four D-51 scenarios against the real purchase path, each check pass/fail (§10) | Every PR (compose stack) |
| Process kill | `test/faults/kill_test.go` (`integration,failpoint` tags) | `agentpayd` killed at each crash point, restart, invariants | Nightly |
| Chart | `infra/helm/agentpay-platform`, `infra/helm/agentpay` | `helm lint`, `helm template` + `kubeconform`, schema rejects bad values (§5.4) | Every PR |
| GitOps manifests | `infra/gitops/{kind,eks}` | `kubeconform` with Argo CD CRD schemas, pinned-version and wave check (§5.6) | Every PR |
| kind | `test/k8s/` (`k8s` tag) | Chart install, `helm test`, smoke purchase (§5.4) | Nightly |
| Argo CD on kind | `test/k8s/argo_*_test.go` (`k8s` tag), `make kind-argocd` | Wave order, drift self-heal, rollback by revert, PostSync smoke (§5.6) | Nightly (wave order, drift); manual (rollback) |
| Audit | `agentpayd audit` / `make audit` | INV-1..INV-6 over the live database | After every suite above |
| Python | `apps/agent/tests/` (pytest) | Client, research agent | Every PR |
| Web | `apps/web/**/*.test.ts(x)` | Lint, build, a few component tests | Every PR |
| Pod kills | manual, `kubectl delete pod` during `make demo` | Live failures on kind (rehearsal) and EKS (demo day) (§5.5) | Manual (M7) |
| Testnet smoke | `make testnet-smoke` | One real Base Sepolia payment | Manual, evidence = tx hash |

---

## 3. Unit tests (pure code)

Table-driven, no I/O, no clock, no goroutines unless the unit is about concurrency. `go test -race ./...` must pass.

| Package | What is tested | Tests |
|---|---|---|
| `internal/money` (D-08) | Add/Sub overflow, compare, parse/format round trip, >6 decimals rejected, JSON as a string of atomic units (`"50000"`) | `TestAmountArithmetic`, `TestParseFormatRoundTrip`, `TestJSONMarshal`, `TestJSONRoundTrip`, `TestJSONUnmarshalRejects`, `FuzzParse`, `FuzzUnmarshalJSON` |
| `internal/x402` (D-03) | Encode/decode of the three headers against **golden files** in `internal/x402/testdata/` (`payment_required.golden`, `payment_signature.golden`, `payment_response.golden`); strict rejection of wrong version, scheme, network; `Match` mismatches | `TestCodecGolden` (`-update` flag regenerates goldens, reviewed in the diff), `TestDecodeRejects`, `TestMatch`, `FuzzDecodePaymentSignature` |
| `internal/evm` (D-16) | EIP-712 domain and `TransferWithAuthorization` hash against a vector from an independent implementation; signature recovers to the signer; authorization builder | `TestTypedDataHashVector`, `TestSignatureRecoversToSigner`, `TestBuildAuthorization` |
| `internal/signer` (D-21) | AES-GCM round trip, wrong master key fails, no key material in logs | `TestEncryptedSignerRoundTrip`, `TestWrongMasterKeyFails`, `TestSignerNeverLogsKey` |
| `internal/payment` state machine (D-13) | **Every legal and every illegal transition**: the test loops over all `State × Event` pairs; legal pairs must match the table in design-decisions.md, all others must return `ErrIllegalTransition` | `TestNextEveryPair`, `TestTerminalStatesAreFinal`, `TestUnknownExitsOnlyViaReconciler` |
| `internal/policy` (D-22) | The two rules plus agent status, each alone with boundaries (`= limit` allowed, `limit + 1 unit` denied, paused agent); evaluation order (first failure wins); reason codes | `TestRuleStatus`, `TestRulePerPurchaseMax`, `TestRuleDailyLimit`, `TestEvaluateOrder` |
| `internal/ledger` builders (D-09, D-10) | `Fund`, `Reserve`, `Settle`, `Release` produce postings that **sum to zero** and hit exactly the D-10 accounts | `TestBuildersSumToZero`, `TestBuilderAccounts` |
| `internal/ratelimit` (D-42) | Limiter middleware with the in-memory fake: `429 rate_limited` + `Retry-After`; a failing client allows the request and bumps the fail-open counter | `TestRateLimited429NoPaymentRow`, `TestLimiterFailsOpen` |
| `internal/config` (D-06, D-48) | Defaults and overrides; required vars; mainnet and bad values refused, all errors reported together; secrets and URL passwords never printed (`fmt`, `slog`) | `TestConfigDefaults`, `TestConfigOverrides`, `TestConfigRejectsMainnet`, `TestConfigRequiresMasterKey`, `TestConfigRequiresDatabaseURLAndAdminToken`, `TestConfigRejectsBadValues`, `TestConfigReportsParseAndValidateErrorsTogether`, `TestConfigNeverPrintsSecrets`, `TestRedactURL`, `TestRedactURLHidesWholeUserinfo` |
| `internal/clock` (D-32) | `Fake` set/advance (also concurrently); `System` returns UTC | `TestFakeSetAndAdvance`, `TestFakeConcurrentAdvance`, `TestSystemIsUTC` |
| `internal/store` (D-29, D-44) | Migration names, ordering, gaps and duplicates; an edited or out-of-order applied migration refused; embedded files parse; connect timeout capped and a black-holed host fails fast | `TestParseName`, `TestLoadMigrationsSortsAndIgnoresNonSQL`, `TestLoadMigrationsRejectsDuplicatesAndBadNames`, `TestLoadMigrationsRejectsGaps`, `TestVerifyAppliedDetectsEdit`, `TestVerifyAppliedRefusesOutOfOrder`, `TestEmbeddedMigrationsParse`, `TestPoolConfigCapsConnectTimeout`, `TestNewPoolFailsFastOnBlackholedHost` |
| `internal/httpapi` (D-29, D-33) | `/livez`; `/readyz` 503 while draining or while the check fails, generic body; request ID echoed or generated, invalid IDs replaced; a panic becomes a logged problem+json 500; missing deps panic | `TestLivez`, `TestReadyz`, `TestReadyzRunsCheck`, `TestRequestIDEcho`, `TestValidRequestID`, `TestRecoveryReturnsProblemAndLogs`, `TestNewRouterPanicsOnMissingDeps` |
| `internal/app` modes (D-01, D-44, D-49) | `api|gateway|worker|all|migrate` argument parsing and dispatch (an unknown mode is `ErrUsage`; `main` exits 2); `/readyz` goes 503 before the HTTP drain; not ready while the schema is behind | `TestModeDispatch`, `TestRunUnknownMode`, `TestAllGracefulShutdown`, `TestReadinessFailsFirst`, `TestSchemaBehindNotReady`, `TestSchemaReady` |
| `internal/reconcile` (D-18) | Decision function over (used?, `validBefore`, now): settle / fail+release / wait | `TestReconcileBranches` |
| `internal/gateway` (D-05) | Order of calls with fake facilitator and fake upstream: no settle on upstream failure | `TestGatewaySettlesAfterUpstream`, `TestGatewayNoSettleOnUpstreamFailure`, `TestGateway402Golden` |
| `internal/payment` orchestrator (D-14) | With recording fakes for store, signer and seller: the state commit happens **before** each side effect | `TestCommitBeforeSideEffect`, `TestRetryReusesAuthorization` |
| `internal/demo` (D-51) | Pure `Compare(expected, observed)` gives one pass/fail per expected outcome; each scenario script's expectations are consistent with its setup; demo mode is off unless `DEMO_MODE=true` | `TestCompareOutcomes`, `TestDemoModeOffByDefault` |

Fuzz seed corpora run as ordinary tests in `make test`; `make fuzz FUZZTIME=60s` fuzzes locally. Crashers are committed
under `testdata/fuzz/<Target>/`.

---

## 4. Integration and concurrency tests

### 4.1 Integration (real Postgres)

- Build tag `integration`. `make test-integration` runs `go test -tags integration ./...` against the compose Postgres,
  Redis and NATS (`make up`); CI uses `postgres:16` and `redis:7` service containers plus `nats:2.15.3-alpine -js -m 8222`
  started with `docker run` (service containers can't take command args), on the same host ports as compose
  (15432, 16379, 14222, 18222).
- Each test gets a fresh database: the harness creates `store_test_<hex>`, runs the migration runner into it, and
  drops it afterwards (`DROP DATABASE … WITH (FORCE)`), so tests can run in parallel and never see each other's rows.
- Covered: migrations (`TestMigrateFresh`, `TestMigrateIdempotent`, `TestMigrateRefusesEditedFile`), `WithTx`,
  append-only postings (`TestPostingsAreAppendOnly`), the deferred zero-sum trigger
  (`TestUnbalancedEntryFailsAtCommit`), budgets (`TestTopUpUpdatesCounterAndLedger`, `TestReserveInsufficientBudget`,
  `TestSettleAndReleaseMatchLedger`), transitions (`TestTransitionRejectsStaleState`, `TestPurchaseEventOrder`),
  idempotency (`TestIdempotentReplaySameResponse`, `TestIdempotencyKeyDifferentBody409`,
  `TestMissingIdempotencyKey400`), policy (`TestPolicyDeniedWritesNoLedger`, `TestPausedAgentDenied`), outbox
  (`TestOutboxSameTransaction`), the HTTP API (`TestCreateAgentShowsKeyOnce`, `TestStatsOverview`,
  `TestPaymentsCursorPagination`), and the end-to-end purchase with `mockfacilitator` and `demo-merchant` started
  in-process (`TestMinimalPurchaseMock`, `TestSettledPurchaseLedger`). The M0 suite is `TestWithTxCommitsAndRollsBack`
  and the migration tests above; the mode skeleton's readiness is unit-tested with a fake schema check (§3).
- Every integration test package ends with an audit check (`audit.MustBeClean(t, db)`), the same queries as §6.

### 4.2 Integration (real Redis and NATS)

Redis and NATS tests use the compose services. Isolation: each Redis test uses a random key prefix
(`test:<random>:`); each NATS test creates its own stream (`TEST_<random>`, subjects `test.<random>.>`) and deletes it
afterwards, so tests run in parallel and never share messages. The stream config under test is the production one
(D-43) apart from the name.

| Test | Covers | Pass condition |
|---|---|---|
| `TestTokenBucketLua` (D-42) | The Lua token bucket with `now` passed in | Burst of N allowed, N+1 denied, one token back after `1/rate` seconds of passed-in time; one round trip per check |
| `TestCatalogCacheHit` (D-42) | 60 s catalog cache | A second `GET /v1/services` inside the TTL is served from Redis without a Postgres query (the catalog only changes by migration, D-24) |
| `TestCatalogFallsThroughWhenRedisDown` (D-42) | Cache miss path | With a closed Redis client, `GET /v1/services` is served from Postgres |
| `TestEnsureStreamIdempotent` (D-43) | Stream setup on worker start | Second call changes nothing; limits, storage and duplicate window match D-43 |
| `TestRelayPublishesAndMarks` (D-25) | Relay happy path | Each outbox row becomes one stream message with `Nats-Msg-Id = event_id`, then `published_at` is set |
| `TestConsumersSurviveRestart` (D-43) | Durable consumers `reconcile-trigger`, `stats` | Messages published while a consumer is stopped are processed after it restarts; none skipped |
| `TestUnknownEventTriggersReconcile` (D-43, D-18) | `reconcile-trigger` | A `payment.unknown` event causes an immediate reconcile attempt; with the consumer stopped, the poller still resolves it |

The duplicate-delivery and outage tests are in §5.3 because they kill or skip something on purpose.

### 4.3 Concurrency

| Test | Setup | Pass condition |
|---|---|---|
| `TestConcurrentReservationsNeverOverspend` (D-12) | One agent, limit $10.00. **1,000 goroutines** each call `Reserve($0.05)` at once (start barrier) | Exactly 200 succeed, 800 get `ErrInsufficientBudget`; `budgets.reserved = 10_000_000`; counter equals ledger balance; INV-1..INV-3 clean; green under `-race` |
| `TestIdempotencyConcurrentSameKey` (D-15) | 50 goroutines send the same `Idempotency-Key` and body | One payment row, one settle call at `mockfacilitator`, 50 identical responses |
| `TestTwoRelaysNeverDoubleClaim` (D-25) | 2 relays, 1,000 outbox rows | Every row published, none claimed twice (stream message count and consumer counts by event ID) |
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
| `settle_lost_response` | Records the nonce as used (settled), then drops the connection before responding | Buyer `UNKNOWN`; reconciler sees nonce used → `SETTLED`; exactly one settlement | `TestFaultSettleLostResponse`, `TestSettleLostResponseReconcilesToSettled`, `TestDemoSettlementTimeout` |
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
| `outbox.after_publish_before_mark` | Relay got the PubAck, crash before marking the row published | outbox row unpublished | Republished with the same `Nats-Msg-Id`; JetStream drops it inside the 2-minute duplicate window (D-43) |
| `consumer.after_effect_before_ack` | Reconcile attempt done (or stats refreshed), crash before ack | message unacked | Redelivered. `reconcile-trigger` and `stats` find `event_id` in `processed_events` and ack without repeating the effect |

`TestKillAtEachCrashPoint` is a table over these rows. For each: start `agentpayd` (the `failpoint` build) with the
env var, send one purchase, wait for the process to exit, restart without the env var, advance past `validBefore`
(D-19) by configuring a short window, wait for the reconciler, then assert:

- the payment is terminal (`SETTLED` or `FAILED`), never stuck;
- `mockfacilitator` settle count for its nonce ≤ 1;
- `budgets.limit = available + reserved + spent` and the counters equal the ledger;
- `make audit` exits 0.

The two outbox/consumer rows assert on events instead of payments: the stream holds exactly one message per
`event_id`, and every consumer's effect happened once (one `processed_events` row per consumer and event ID).

### 5.3 Dependency outages (Redis, NATS)

Outage tests stop and start the **real** compose container (`docker compose stop redis` / `start`, driven from the
test through a small helper) rather than injecting errors into a client. They run serially (`-p 1`) because the
containers are shared. Each ends with the §6 audit.

| Test | Setup | Pass condition |
|---|---|---|
| `TestPurchaseSucceedsWhenRedisDown` (D-42) | Stop Redis, run 20 purchases, start Redis | All 20 settle; no `429`; `agentpay_ratelimit_fail_open_total` ≥ 20; catalog served from Postgres; audit clean. Budget still caps spend: an agent with $0.10 left gets `insufficient_budget` on the third $0.05 purchase |
| `TestOutboxDrainsAfterNatsOutage` (D-25, D-43) | Stop NATS, run 50 purchases, check `agentpay_outbox_pending` = 50, start NATS | All 50 purchases settle while NATS is down (the payment path never waits on NATS); after restart the backlog reaches 0 within 30 s; each consumer has each of the 50 event IDs in `processed_events` **exactly once**; stream message count = 50 |
| `TestRelayCrashAfterPublishNoDuplicateDelivery` (D-25, D-43) | Relay publishes a batch, the test stops it before the mark (hook), restart the relay | The rows are republished with the same `Nats-Msg-Id`; stream message count is unchanged; each consumer handles each event once |
| `TestConsumerRedeliveryIsIdempotent` (D-43) | A consumer handles a message, the test withholds the ack, JetStream redelivers after `AckWait` | `processed_events` has one row per `(consumer, event_id)`; the effect (reconcile attempt, stats refresh) ran once; delivery count = 2 |

### 5.4 Helm chart and kind

The chart is tested at three levels, cheapest first. Commands are in [deployment.md](deployment.md).

| Level | What runs | Catches | Runs |
|---|---|---|---|
| Lint | `helm lint infra/helm/<chart> -f <values>` for both charts (`agentpay-platform`, `agentpay`) and each of `values.yaml`, `values-kind.yaml`, `values-eks.yaml`; each chart's `values.schema.json` validates every values file | Template syntax errors, missing required values, wrong types (planted `replicas: "two"` must fail) | Every PR |
| Render + schema | `helm template <chart> infra/helm/<chart> -f <values> \| kubeconform -strict -summary -kubernetes-version <EKS version>` for both charts with the kind and EKS values | Invalid Kubernetes objects, wrong API versions, typos in field names; a script also asserts every container sets requests/limits, both probes and `runAsNonRoot`, that the migrate Job is a `pre-install,pre-upgrade` hook (D-44), and prints the summed requests of both charts plus the Argo CD values against one `t4g.medium`'s allocatable (D-46) | Every PR |
| `helm test` | A hook pod (`helm.sh/hook: test`, non-root `curl`) that calls `/readyz` on the api and gateway Services and exits non-zero on anything but `200` | Pods that start but are not ready: wrong `DATABASE_URL`, migrations not applied, missing Secret | kind nightly (plain Helm path). Argo CD does not run `helm test` hooks; under Argo CD the PostSync smoke Job does this job (§5.6) |

**kind smoke test** (`make kind-up`, `test/k8s/smoke_test.go`, build tag `k8s`): create a kind cluster, load the
locally built images, `make k8s-secrets` with test values, `helm upgrade --install` of `agentpay-platform` and then
`agentpay` with `values-kind.yaml` on a **fresh** cluster, wait for the migrate hook Job and all Deployments, run
`helm test agentpay`, then over `kubectl port-forward` create an agent,
top it up and make one purchase through `mockfacilitator`, and finally run `agentpayd audit` inside the cluster
(`kubectl exec deploy/agentpay-api -- agentpayd audit`). Pass: `helm test` green, the purchase is `SETTLED`, the
`stats` consumer recorded its `payment.settled` event in `processed_events`, audit exits 0. Test name: `TestKindSmoke`.

### 5.5 Pod kills (manual: kind rehearsal, EKS demo day)

Process kills (§5.2) prove the code's crash points in CI. Pod kills show the same thing through Kubernetes (the
scheduler, probes, PVC reattach, the migrate hook not re-running). In v1 they are a **manual, live** check, not an
automated suite (the automated kind pod-kill suite and the outage-under-load tests are post-1.0): while `make demo`
runs, the operator injects a failure, and the demo's own checks plus `agentpayd audit` are the pass condition. They are
rehearsed on compose and kind (WBS 7.1.2) and shown on EKS on demo day (WBS 7.2.3).

| Failure injected | Expected |
|---|---|
| Redis stopped (`docker compose stop redis`; on kind/EKS the Redis pod deleted or scaled to 0, Argo CD self-heal restores it) | Rate limiting fails open; every purchase still settles; `agentpay_ratelimit_fail_open_total` rises; every demo check passes |
| `kubectl delete pod -l app.kubernetes.io/component=worker` mid-run | Outbox backlog pauses and drains after the new pod starts; the restart sweep and reconciler resume (`settlement-timeout` still resolves to `SETTLED`); no duplicate consumer effect; every demo check passes |

Pass condition after the pod is back and the reconciler has run: `make demo` exits 0, every payment terminal,
`mockfacilitator` settle count per nonce ≤ 1, outbox backlog 0, `agentpayd audit` exits 0. Output and screenshots are
the M7 evidence.

### 5.6 GitOps checks (Argo CD, D-50)

On EKS nothing is installed by hand: Argo CD syncs `infra/gitops/eks/` (D-50). These checks prove the GitOps layout
itself works, cheapest first, and they all run on kind before the same steps are repeated once on EKS (WBS 6.3, 6.5).
Rehearsals that need a git change (a bump or a revert) point the kind root Application at a throwaway branch
(`make kind-argocd REVISION=rehearsal/<date>`), so `main`'s history is only changed by real releases.

| Check | What runs | Catches | Runs |
|---|---|---|---|
| Manifest schema | `kubeconform -strict -summary` on `infra/gitops/**` with the Argo CD CRD JSON schemas (`Application`), plus a script asserting every `targetRevision` of an OCI chart source is an exact SemVer, both env folders list the same Applications, sync waves are `0` (platform) and `1` (app), and nothing under `infra/gitops/` is a `Secret` | Typos in Application fields, a floating or missing chart version (D-45), a wave swapped, a secret committed (D-48) | Every PR (chart job) |
| Diff / dry run | In the kind rehearsal, `argocd app diff agentpay --revision <bump commit>` (and `argocd app sync --dry-run`) before the bump is merged | A bump that changes more than versions, an unexpected prune, a values change that would recreate the Postgres StatefulSet | Kind rehearsal; before any EKS bump that touches the platform chart |
| Wave order | `TestArgoWaveOrder` (`test/k8s/`, `k8s` tag) on `make kind-argocd`: from the Applications' `status.operationState` and the Job's timestamps, asserts `agentpay-platform` reached Healthy **before** `agentpay` started syncing, and the PreSync migrate Job completed **before** any app Deployment rolled | Migrate running before Postgres exists, a missing `sync-wave` annotation, a hook mapped to the wrong phase | Nightly (kind); once on EKS (manual) |
| Drift self-heal | `TestArgoDriftSelfHeal`: `kubectl scale deploy/agentpay-api --replicas=0`, then wait (bounded, 3 min) for Argo CD to restore the git value without anyone running a sync; the Application goes OutOfSync → Synced | `selfHeal` off, `ServerSideApply` field-ownership conflicts, a field ignored by mistake | Nightly (kind); once on EKS (manual, WBS 6.5.3) |
| Rollback | `TestArgoRollbackByRevert`: on the rehearsal branch, bump to version N+1, wait for Synced/Healthy, `git revert` the bump, wait for Synced/Healthy at version N; a mock purchase works after both moves and `agentpayd audit` exits 0 | A rollback that needs manual steps, an app version that refuses the schema left by a newer migrate (D-44 readiness gate), lost data | Kind rehearsal (manual, needs a branch push); once on EKS (manual, WBS 6.5.4) |
| Post-sync smoke | A Job annotated `argocd.argoproj.io/hook: PostSync` in the `agentpay` chart (`smoke.enabled`): checks `/readyz` on api and gateway and, on kind (`values-kind.yaml`, mockfacilitator), makes one purchase and expects `SETTLED`. A failed Job fails the sync. On EKS it only checks `/readyz` (a purchase would spend testnet USDC on every sync; `make testnet-smoke` covers EKS). Argo CD does not run `helm test` hooks, so the `helm test` pod (§5.4) covers the plain Helm path and this Job covers the GitOps path | A sync that is "Healthy" but cannot serve a purchase: wrong Service names between charts, missing Secret keys, migrations behind the app | Every Argo CD sync (kind and EKS) |

Pass for the kind rehearsal (`make kind-argocd`): root, `agentpay-platform` and `agentpay` Synced/Healthy, the four
`TestArgo*`/PostSync checks above green, `agentpayd audit` exits 0. The EKS run of the same checks is manual and
recorded as M6 evidence (an `argocd app list` screenshot, Application history for drift and rollback).

---

## 6. Invariant audit (`make audit`)

`agentpayd audit` runs these checks against the database and prints every violating row; `make audit` exits non-zero
on any row. It runs after every integration, fault and kill run and every `make demo`, and on demand against the compose stack. Table
and column names follow [data-model.md](data-model.md); if that doc names these invariants differently, the M2
docs-sync leaf (WBS 2.8.1) makes them agree.

| ID | Invariant | Check (sketch) |
|---|---|---|
| INV-1 | **Balanced ledger.** Every journal entry's postings sum to zero (D-09) | `SELECT entry_id FROM postings GROUP BY entry_id HAVING SUM(amount) <> 0` |
| INV-2 | **Counters equal ledger.** For each agent, available, reserved, and spent counters agree with their ledger accounts (D-11) | Compare `limit_amount - reserved - spent` against available postings and compare the other two counters directly |
| INV-3 | **No overspend.** `reserved ≥ 0`, `spent ≥ 0`, `reserved + spent ≤ limit` for every agent (D-12) | `SELECT agent_id FROM budgets WHERE reserved < 0 OR spent < 0 OR reserved + spent > "limit"` |
| INV-4 | **No duplicate settlement.** At most one `SETTLED` payment per `(payer, nonce)` and per `(agent, idempotency key)`; non-null `tx_hash` values are unique (D-15, D-16) | `GROUP BY payer, nonce HAVING COUNT(*) FILTER (WHERE state='SETTLED') > 1`, same for keys and tx hashes |
| INV-5 | **Reservation matches state.** Payments in `RESERVED`, `SIGNED`, `SUBMITTED`, `UNKNOWN` hold their full amount. `SETTLED` has one settle entry and no residual reservation. `DENIED` and `FAILED` hold zero (D-10, D-17) | Compare each payment's postings with its state and reconcile each agent's total reserved balance with in-flight payments |
| INV-6 | **Legal history.** The payment history follows `Next()` from `CREATED` and ends in the stored state. `APPROVED` may appear in history as part of reservation but cannot persist as the current state (D-13) | Replay events and check the stored state |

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
| D-22 policy order | Swap the two rules or drop per-purchase max | `TestEvaluateOrder`, `TestRulePerPurchaseMax`; `TestDemoResearchAgent` (premium report no longer denied) |
| `make audit` itself | Fixtures in `TestAuditDetectsPlantedViolations` | each INV reported |
| D-32 no `time.Now` in domain code | Throwaway `time.Now()` in `internal/policy` | `make lint` (forbidigo) |
| D-42 Redis fails open | `-tags plant_failclosed`: limiter returns an error on Redis failure | `TestPurchaseSucceedsWhenRedisDown` |
| D-25 / D-43 publish dedupe | Publish without `Nats-Msg-Id` | `TestRelayCrashAfterPublishNoDuplicateDelivery` (two stream messages) |
| D-43 idempotent consumers | Skip the `processed_events` check | `TestConsumerRedeliveryIsIdempotent` |
| D-25 payment path never waits on NATS | Publish synchronously inside the purchase transaction | `TestOutboxDrainsAfterNatsOutage` (purchases fail while NATS is down) |
| D-44 chart schema | `replicas: "two"` in a test values file | `helm lint` with `values.schema.json` |
| D-44 pod hardening | Remove `runAsNonRoot` from one template | chart render-check script in the PR chart job |
| D-45 pinned chart versions | `targetRevision: "*"` (or `1.x`) in a test copy of an Application | gitops check script in the PR chart job (§5.6) |
| D-50 sync waves | Swap the waves of the two Applications on the rehearsal branch | `TestArgoWaveOrder` (app syncs before the platform is Healthy; migrate fails or runs first) |
| D-50 self-heal | `selfHeal: false` on the rehearsal branch | `TestArgoDriftSelfHeal` (times out with the drift still in place) |
| D-50 post-sync smoke | `smoke.enabled` with a wrong api Service name | PostSync Job fails and the Application sync is marked failed |
| D-51 demo off by default | Default `DEMO_MODE` to `true` in config | `TestDemoModeOffByDefault` |
| D-51 demo checks can fail | A wrong expectation (5 settles in `concurrent-burst`), or the D-12 guard removed with `plant_noguard` | `make demo` exits non-zero; `TestDemoConcurrentBurst` |

The M2 budget test admitted 200 of 1,000 concurrent $0.05 reservations against a $10.00 budget. With
`plant_noguard`, it failed as expected. The other 800 attempts reached the database's `budgets_within_limit` check
instead of returning `ErrInsufficientBudget` from the guarded update.

Removing the per-purchase rule and changing the rule order separately made the named D-22 unit tests fail.
The mock sandbox also returned `per_tx_max` and `agent_paused` for a funded agent and kept its full $1.00 available.

---

## 8. Python agent tests (pytest)

- `apps/agent/tests/`, Python 3.12, `pytest` and `ruff` (dev-only, recorded in D-29 per WBS 0.1.5).
- Unit tests use `httpx.MockTransport` (part of `httpx`, no extra mocking library): `test_client.py` (headers,
  `Idempotency-Key` generation and reuse on retry, problem+json → typed exceptions, money as strings).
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
- No end-to-end browser suite in v1; each of the four screens (Overview, Agents, Transactions + Payment detail, Demo)
  is checked by hand against [wireframes.md](wireframes.md) with a screenshot (WBS 5.6.1). The Demo screen's logic is
  covered by the backend demo tests (§10); the screen only renders their checks.

## 10. Demo scenarios (D-51)

The demo runner (`internal/demo`) exists only when `DEMO_MODE=true` (sandbox config; default `false`). It drives the
**real** `POST /v1/purchases` path with a dedicated demo agent, so a demo step runs exactly the code a real agent runs.
Each scenario is a pure script of steps plus expected outcomes; a pure `Compare(expected, observed)` turns them into
one pass/fail check per outcome, and every scenario ends with the INV-1..INV-6 audit as its last check. Every scenario
starts with `POST /v1/admin/demo/reset` (fresh demo agent and budget), so runs are independent and repeatable. The demo
agent's policy is per-purchase max $0.50 with a daily limit above its budget, and its rate-limit burst is at least 50,
so neither shapes a scenario by accident.

| Scenario | Setup and steps | Expected outcomes (checks) | Invariant it proves | Test |
|---|---|---|---|---|
| `research-agent` | $1.00 budget; buy market data, news, sentiment, then the premium report ($0.80) | Three `SETTLED` ($0.22 = `220000` units spent); premium report `DENIED` (`policy_denied`, per-purchase max) with **no** ledger rows; `spent` equals the `agent:{id}:spent` balance | Counters equal ledger and every entry balances (INV-1, INV-2); a policy denial moves no money (D-22) | `TestDemoResearchAgent` |
| `duplicate-retry` | Same `Idempotency-Key` and body sent 5× | One payment, one settle call at `mockfacilitator`, five identical responses, `spent` = one price | No duplicate settlement (INV-4; D-15, D-16) | `TestDemoDuplicateRetry` |
| `concurrent-burst` | $0.20 budget; 50 parallel $0.05 purchases (start barrier) | Exactly 4 `SETTLED`, 46 `insufficient_budget`, `reserved + spent ≤ limit`, `spent` = `200000` units | No overspend (INV-3; D-12) | `TestDemoConcurrentBurst` |
| `settlement-timeout` | `mockfacilitator` set to `settle_lost_response` for one call | Payment goes `UNKNOWN` with its amount still reserved; `reconcile-trigger` (or the poller) resolves it to `SETTLED`; one settlement for the nonce | Reservation matches state and history is legal (INV-5, INV-6); never release on a guess (D-17, D-18) | `TestDemoSettlementTimeout` |
| (mode guard) | `DEMO_MODE` unset | No runner constructed; `/v1/admin/demo/*` returns 404 | Demo code cannot run outside a sandbox config (D-51) | `TestDemoModeOffByDefault` |

The four `TestDemo*` scenario tests are integration tests (`integration` tag) against the compose stack with
`mockfacilitator`; `TestDemoModeOffByDefault` is a unit test. `make demo` runs the same four scenarios against a
running stack through the admin endpoints, prints every check and **exits non-zero on any failed check**. It runs:

- on every PR, in the `pr.yml` demo smoke job (`make up` with `DEMO_MODE=true`, `make demo`, `make audit`);
- on kind and on EKS (via Argo CD, with `mockfacilitator` and `DEMO_MODE` enabled in the values file) on demo day (M7),
  including the live failures in §5.5.

The demo never runs on testnet: the real Base Sepolia payment is shown separately with `make testnet-smoke` (§11).

## 11. Testnet smoke test (manual)

- `make testnet-smoke` with `FACILITATOR=public` and a funded agent EOA ([faucet runbook](testnet-setup.md)): the research
  agent buys market data ($0.05).
- **Evidence = the tx hash.** Paste it into the milestone's exit evidence and CHANGELOG; sepolia.basescan.org must show
  a 50,000-unit USDC transfer from the agent's address to the service's `payTo`.
- Run in M1 (first real payment), on EKS in M6 (over `kubectl port-forward`, WBS 6.5.2) and locally on the v1.0
  release candidate (M7, D-51). Never part of CI: it needs secrets, faucet funds
  and a third-party service (risks in the roadmap §4).
- The daily reconciliation report (D-18) run against Base Sepolia after a smoke test must show 0 mismatches.

## 12. Make targets and CI matrix

Targets marked *(added in M<n>)* are planned and not in the Makefile yet; `make help` lists what exists.

| Make target | Runs |
|---|---|
| `make help` | List targets |
| `make fmt` / `fmt-check` | `golangci-lint fmt` (gofmt + goimports formatters) write / `--diff` check, in both Go modules |
| `make vet` | `go vet ./...` |
| `make lint` | `golangci-lint run` (incl. the forbidigo `time.Now` rule); golangci-lint is pinned by the `tool` directive in `apps/backend/go.mod` |
| `make test` | `go test ./...` in `apps/backend` and `test` (unit + fuzz seed corpora) |
| `make race` | `go test -race ./...` |
| `make test-integration` | `go test -tags integration -count=1 ./...` against compose Postgres, Redis and NATS (`make up` first) |
| `make build` | `agentpayd`, `demo-merchant`, `mockfacilitator` into `bin/`, version and commit stamped via `-ldflags` |
| `make up` / `down` | `docker compose up -d --wait` (Postgres, Redis, NATS) / `docker compose down` (`V=1` also deletes volumes) |
| `make migrate` | `go run ./cmd/agentpayd migrate` against the compose Postgres |
| `make clean` | Remove `bin/` |
| `make outage` | `go test -tags integration -p 1 ./test/outage/...` (§5.3) *(added in M3)* |
| `make faults` | `go test -tags integration,failpoint -p 1 ./test/faults/...` *(added in M3, WBS 3.3)* |
| `make helm-check` | `helm lint` + `helm template \| kubeconform` for both charts and each values file + render-check script (§5.4) + `kubeconform` and the gitops check on `infra/gitops/` (§5.6) *(added in M6)* |
| `make kind-up` / `kind-down` | Create kind, load images, install both charts with plain Helm, run `TestKindSmoke` / delete the cluster *(added in M6)* |
| `make kind-argocd` | Create kind, install Argo CD (same pinned chart and minimal values as Terraform), `make k8s-secrets`, apply the kind root Application (`REVISION=` to track a rehearsal branch), run `TestArgoWaveOrder` and `TestArgoDriftSelfHeal` (§5.6) *(added in M6)* |
| `make k8s-secrets` | Create `agentpay-secrets` from `.env` on kind (D-48; on EKS Terraform creates it from SSM) *(added in M6)* |
| `make eks-up` / `eks-down` | `terraform apply` in `infra/terraform/eks` (cluster, Argo CD, root Application) / the verified teardown order: delete the root Application with cascade, delete leftover PVCs and wait for their EBS volumes, then `terraform destroy` (manual, costs money while up) *(added in M6)* |
| `make audit` | `agentpayd audit` checks INV-1 through INV-6 against a consistent snapshot of the M2 tables |
| `make demo` | Reset and run the four demo scenarios against a running stack; non-zero exit on any failed check (§10) *(added in M5)* |
| `make testnet-smoke` | §11 (manual) *(added in M1)* |
| `make all` | `fmt-check vet lint test build` |

Three workflows (D-37); only `pr.yml` exists today, and its Go job runs `fmt-check`, `vet`, `lint`, `test`, `race`,
`test-integration` and `build` (the Python and web jobs skip until their apps have a project file). `pr.yml` must stay fast (target under 15 minutes); anything slow or stateful runs nightly; the
tag workflow only builds and publishes what nightly already proved, then opens the version-bump PR. **Merging that PR
is the deploy** (D-50): Argo CD in the cluster pulls it. CI never holds AWS or cluster credentials (D-37, D-46).

| Check | `pr.yml` (every PR and push to `main`) | `nightly.yml` | `release.yml` (tag `v*`) | Manual |
|---|---|---|---|---|
| Go fmt, vet, lint | yes | | yes | |
| Go unit (`-race`) | yes | | yes | |
| Integration (Postgres, Redis, NATS services) | yes | yes | yes | |
| Concurrency | yes (`-count=1`) | yes (`-count=20`) | | |
| Redis/NATS single-outage tests (§5.3) | yes | yes | | |
| Fault scenarios (§5.1) | short subset (`verify_5xx`, `settle_lost_response`) | all | | |
| Process-kill suite (§5.2) | | yes | | |
| Demo smoke: `make up` (`DEMO_MODE=true`) + `make demo` + `make audit` (§10) | yes | | | yes (kind, EKS on demo day) |
| `make audit` after suites | yes | yes | | |
| Planted-failure checks (§7) | yes (each plant build expected to fail) | | | |
| Python (ruff, pytest unit) | yes | integration marker | | |
| Web (lint, build, component tests) | yes | | yes | |
| `helm lint` + `kubeconform` + render check, both charts (§5.4) | yes | | yes | |
| `kubeconform` + gitops check on `infra/gitops/` (§5.6) | yes | | yes | |
| Multi-arch image build (amd64 + arm64) | build only, amd64 (cache warm) | | build + push to GHCR | |
| Package + push both charts to `oci://ghcr.io/.../charts` (D-45) | | | yes | |
| Open the version-bump PR in `infra/gitops/{kind,eks}` (D-37, D-50) | | | yes (`GITHUB_TOKEN` only) | |
| Merge the bump PR → Argo CD syncs (release) | | | | yes (a human merges; the bump PR's own `pr.yml` run must be green) |
| kind smoke test, `helm test` (§5.4) | | yes | | |
| Argo CD on kind: `TestArgoWaveOrder`, `TestArgoDriftSelfHeal`, PostSync smoke (§5.6) | | yes | | |
| `argocd app diff`, `TestArgoRollbackByRevert` on kind (§5.6) | | | | yes (rehearsal branch) |
| Testnet smoke (§11) | | | | yes, evidence = tx hash |
| Terraform `fmt -check`, `validate` (D-46) | yes (no AWS credentials needed) | | | |
| Terraform `plan` / `apply` / `destroy`, Argo CD sync on EKS, drift and rollback on EKS, demo and live failures on EKS (§5.5) | | | | yes (costs money; `make eks-down` after) |

## 13. What "passing" means

A milestone's tests pass when the CI run is green **and** `make audit` is clean after it **and** every safety check
touched by the milestone still fails in its planted form. A flaky safety test is treated as a failing one until the
cause is found.
