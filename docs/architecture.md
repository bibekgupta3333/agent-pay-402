# AgentPay Architecture

> Builds on [`design-decisions.md`](design-decisions.md); decision IDs (`D-xx`) refer to it and are binding.
> Behaviour (flows, state machine, crash matrix, ledger postings): [`system-design.md`](system-design.md).
> API shapes: [`api-design.md`](api-design.md). Tables: [`data-model.md`](data-model.md). Wire format:
> [`x402-protocol.md`](x402-protocol.md). Tests: [`testing.md`](testing.md). Tasks: [`../WBS.md`](../WBS.md).
> UI: [`wireframes.md`](wireframes.md). Helm charts, Argo CD, EKS and Terraform details: [`deployment.md`](deployment.md).
>
> AgentPay is a learning project on **testnet only** (D-06). Numbers below are defaults or test targets, not measured results.

---

## 1. Goals and non-goals

### 1.1 Goals

| # | Goal | Decision |
|---|------|----------|
| G1 | Agents buy x402-protected resources through one HTTP call; AgentPay handles the 402, policy, budget, signing and ledger | D-02, D-03 |
| G2 | Sellers put any HTTP API behind an x402 gateway; the buyer is charged only if the upstream succeeded | D-05 |
| G3 | **Zero overspend**: an agent never spends or reserves more than its budget, even under 1,000 concurrent requests | D-12 |
| G4 | **At most one transfer per payment**, across retries, crashes and duplicate requests | D-15, D-16 |
| G5 | Every crash leaves each payment in a known state that is resumed or safely abandoned; nothing is released on a guess | D-13, D-14, D-17, D-18 |
| G6 | A double-entry ledger that always balances and always matches the budget counters | D-09, D-10, D-11 |
| G7 | Spending rules are data, evaluated by pure functions: agent status, per-purchase max, daily limit | D-22 |
| G8 | Reliable domain events: outbox → NATS JetStream, each event's effect observed once per `event_id` by the two consumers (`reconcile-trigger`, `stats`) | D-25, D-43 |
| G9 | One image, three modes (`api`, `gateway`, `worker`), one database; `docker compose up` locally, two Helm charts (platform + app) on kind and EKS, deployed to EKS by Argo CD | D-01, D-36, D-44, D-50 |
| G10 | **Redis and NATS are never on the money-correctness path.** Either can be down and purchases still reserve, settle and balance correctly | D-12, D-42, D-43 |
| G11 | Minimal footprint: one replica per mode, one small Spot node, the whole stack destroyed after a demo | D-46 |
| G12 | A built-in demo (sandbox only) that drives the real purchase API through four scripted scenarios and checks each guarantee live | D-51 |

### 1.2 Non-goals

| Non-goal | Why |
|----------|-----|
| Microservices, Kafka, SQS, service mesh, Karpenter | D-01, D-07. Modes share code, schema and release; NATS JetStream is the only broker (D-43) |
| Redis or NATS as a source of truth | D-12, D-42. Budgets, idempotency, payment state and the ledger live only in Postgres |
| Redis/NATS HA, multi-AZ, NAT gateways, autoscaling beyond 2 nodes | D-07, D-46. One replica each is enough to show the engineering |
| Mainnet, real funds, fiat, KYC | D-06, D-07. No mainnet config path exists |
| Refunds, `upto` scheme, dynamic pricing | D-07, D-24. Fixed price per call |
| Multi-tenant auth, SSO | D-07, D-20. Single admin token, localhost sandbox |
| Non-custodial agent wallets | D-21. Custody is what puts policy in the signing path |
| Worker scale-out or HA for Postgres | One worker replica guarded by an advisory lock (§6); single-pod Postgres (D-47) |
| Webhooks, MCP server, human approvals, marketplace admin | D-07, D-23, D-24, D-26, D-27. Removed from v1; the catalog is seeded by a migration and read-only |
| OpenTelemetry tracing, Grafana/Tempo, k6 load tests | D-07, D-34. Logs + Prometheus `/metrics` only; load is driven by Go tests and the demo |

### 1.3 Fault model

| Fault | In scope | How it is handled |
|-------|----------|-------------------|
| `agentpayd` crash or `kill -9` at any line (any mode) | Yes | Persist before acting (D-14); the worker's restart sweep resumes, `abandon`s (D-13) or marks `UNKNOWN` (D-17) |
| Pod eviction, rolling update, Spot node reclaim (2-min notice) | Yes | SIGTERM → graceful shutdown (§6.1); anything cut off past the grace period is the crash row above. A reclaimed single node stops every pod, Postgres included; on restart all state comes back from Postgres and the sweep resumes |
| Redis outage | Yes | Rate limiting fails **open** (log + `ratelimit_fail_open_total`); catalog and stats caches fall through to Postgres. Budget still caps spend (D-12, D-42) |
| NATS outage | Yes | Payments unaffected (the payment path never touches NATS, D-43). Outbox rows stay unpublished and drain in order when NATS returns; dashboard stats lag up to the 30 s cache TTL; `UNKNOWN` resolution falls back to polling (D-18) |
| JetStream volume lost (PV deleted) | Partly | Events already marked published but not yet consumed are lost to consumers; an operator republishes from the outbox (`published_at` reset). Payment state is unaffected |
| Facilitator timeout or 5xx | Yes | Before settle ⇒ no charge; at or after settle ⇒ `UNKNOWN` (D-17) |
| Upstream (seller API) failure | Yes | Gateway does not settle (D-05); buyer releases the reservation |
| Agent retries the same request (network blip, impatience) | Yes | `Idempotency-Key` (D-15) + stored nonce (D-16) |
| Concurrent requests from one agent | Yes | Conditional `UPDATE` on `budgets` (D-12) |
| Chain RPC lag or outage | Yes | Reconciler only decides from a block whose timestamp proves expiry (D-18) |
| Postgres restart | Yes | Transactions roll back; in-flight requests fail; state is consistent |
| Malicious or lying facilitator | **No** | Trusted to report verify/settle honestly; the daily report would detect drift |
| Theft of mainnet funds, key exfiltration by a host attacker | **No** | Testnet only (D-06); keys encrypted at rest only (D-21) |
| Malicious seller replaying a buyer signature | **No** | The EIP-3009 nonce stops a second transfer; nothing more is attempted |

---

## 2. System context

```mermaid
flowchart LR
    AG["Python agent<br/>agent/ (httpx)"]

    subgraph AP["agentpayd: one image, three modes (D-01)"]
        subgraph MAPI["mode api"]
            BUY["Buyer broker<br/>:8080 /v1"]
            ADM["Admin API<br/>:8080 /v1/admin"]
            DEMO["Demo runner<br/>internal/demo<br/>(DEMO_MODE only, D-51)"]
        end
        subgraph MGW["mode gateway"]
            GW["Seller gateway<br/>:8081"]
        end
        subgraph MWK["mode worker (1 replica)"]
            WK["outbox relay, NATS consumers,<br/>reconciler, restart sweep"]
        end
    end

    DM["demo-merchant :9001<br/>paid upstream APIs"]
    FAC["Facilitator<br/>public testnet or mockfacilitator :9002<br/>(mock also serves a fake chain view, D-04)"]
    CHAIN[("Base Sepolia<br/>USDC (EIP-3009)")]
    PG[("PostgreSQL 16<br/>source of truth")]
    RD[("Redis 7<br/>rate limit + caches only")]
    NATS[("NATS JetStream<br/>AGENTPAY_EVENTS")]
    WEB["Dashboard (Next.js) :3000"]

    AG -->|"POST /v1/purchases<br/>Bearer key"| BUY
    ADM -->|"POST /v1/admin/demo/*"| DEMO
    DEMO -->|"POST /v1/purchases<br/>demo agent key"| BUY
    DEMO -. "POST /_scenario<br/>(settlement-timeout)" .-> FAC
    BUY -->|"x402 over HTTP<br/>PAYMENT-SIGNATURE"| GW
    GW -->|forward| DM
    GW -->|"/verify, /settle"| FAC
    FAC -->|transferWithAuthorization| CHAIN
    WK -->|"authorizationState (RPC)"| CHAIN
    MAPI & MGW & MWK --- PG
    MAPI -. "fail-open" .-> RD
    WK -->|"publish (Nats-Msg-Id)<br/>+ durable consumers"| NATS
    WK -. "stats refresh" .-> RD
    WEB -->|"admin token"| ADM
```

The broker calls the gateway **over HTTP**, even when both run in the same process (`agentpayd all`). The two roles
share no state except the catalog (D-02), so the buyer works against any x402 V2 seller and the gateway works for any
x402 V2 buyer.

Solid lines to Postgres are the money path. Dotted lines to Redis are optional: every call has a Postgres fallback or
fails open. Only the worker talks to NATS; the api and gateway never connect to it, so a NATS outage cannot block or
fail a purchase (D-43).

The demo runner lives in **api** mode and exists only when `DEMO_MODE=true` (sandbox config; D-51). It is a client of
the agent API, like the Python agent: it calls `POST /v1/purchases` over HTTP with a dedicated demo agent's key, so
every demo step runs through auth, rate limiting, idempotency, policy, the D-12 reservation and the gateway exactly as a
real purchase does. Its only private hook is scripting `mockfacilitator` faults for the settlement-timeout scenario.

---

## 3. Component view of `agentpayd`

```mermaid
flowchart TB
    subgraph HTTP["internal/httpapi (handlers, auth, problem+json)"]
        H1["/v1 agent routes"]
        H2["/v1/admin operator routes"]
    end
    GWP["internal/gateway<br/>x402 reverse proxy"]

    PAY["internal/payment<br/>orchestrator + state machine"]
    POL["internal/policy<br/>rules + engine"]
    IDEM["internal/idempotency"]
    AGT["internal/agent<br/>agents, keys, budgets"]
    CAT["internal/catalog"]
    LED["internal/ledger"]
    REC["internal/reconcile"]
    OBX["internal/outbox<br/>writer + relay"]
    EVT["internal/events<br/>JetStream wrapper"]
    RL["internal/ratelimit"]
    CCH["internal/cache"]
    DMO["internal/demo<br/>Runner (DEMO_MODE only)"]

    SIG["internal/signer"]
    FACC["internal/facilitator"]
    EVM["internal/evm"]
    X4["internal/x402 (pure)"]
    MON["internal/money (pure)"]
    ST["internal/store<br/>pgx pool, WithTx, migrations"]
    CLK["internal/clock"]

    H1 --> RL & PAY & IDEM & CAT & AGT
    H2 --> AGT & CAT & PAY & REC & DMO
    DMO -->|"HTTP /v1/purchases"| H1
    DMO --> AGT
    H1 & H2 -.-> CCH
    PAY --> POL & AGT & LED & IDEM & SIG & X4 & OBX
    GWP --> CAT & FACC & X4 & LED
    REC --> EVM & LED & OBX & AGT & EVT
    OBX --> EVT
    SIG --> EVM
    FACC --> X4
    PAY & GWP & REC & OBX & AGT & LED & IDEM --> ST
    POL & LED & X4 & AGT --> MON
```

Modes pick which of these are started (D-01): **api** = `httpapi` `/v1` + `/v1/admin` and everything they call
(plus `demo` when `DEMO_MODE=true`; otherwise its routes are not registered and return `404`);
**gateway** = `gateway` only; **worker** = `outbox` relay and consumers, `reconcile`. `ratelimit` and `cache` (Redis)
are used by `api` (`httpapi` caches `GET /v1/services` and stats responses; `catalog` itself always reads Postgres, so
the broker's price check and the gateway never see a stale price) and by the worker's stats consumer; `events` (NATS)
only by the worker. `payment` writes outbox rows through `store`, never through `events`.

**Command line (as built in M0, `internal/app`).** `agentpayd [-h | --help] [--version] <mode>` with exactly one mode:
`api` (listens on `API_ADDR`, default `:8080`), `gateway` (`GATEWAY_ADDR`, default `:8081`), `worker`, `all` (both
servers and the worker in one process, errgroup: the first failure stops the rest), or the one-shot `migrate`. Exit
codes: `0` on a clean stop, `--help` or `--version` (prints `agentpayd <version> (<commit>)`); `1` on a config error,
a failed DB connect or migration, or a runtime error; `2` on a bad command line (usage on stderr). Every mode except
`worker` opens the Postgres pool at start; `api` and `gateway` are ready only when the schema version is at least the
latest migration embedded in the binary (D-44). In M0 the routers serve only `/livez` and `/readyz`, and the worker
only logs a heartbeat every 30 s.

### 3.1 Package responsibilities (D-30: ~70 % OOP, ~30 % functional)

| Package | Responsibility | OOP types (structs / interfaces) | Pure functions |
|---------|----------------|----------------------------------|----------------|
| `money` | Atomic USDC amounts (D-08) | — | `Parse(s)` (decimal USDC), `ParseUnits(s)` (canonical units), `ParsePositive`/`ParseUnitsPositive`, `Amount.String()` (units) / `Format()` (decimal), `Add`, `Sub`, `Neg`, `Sum` (overflow-checked), JSON as a units string |
| `x402` | V2 wire types and header codec (D-03) | `PaymentRequired`, `PaymentRequirements`, `PaymentPayload`, `SettlementResponse` (value types) | `EncodeHeader(v)`, `DecodeHeader(s)`, `MatchRequirements(req, payload) error` |
| `evm` | EIP-712 hashing, EIP-3009 authorization, USDC RPC (D-16, D-18) | `USDCClient` (struct; `AuthorizationState`, `FindAuthorizationUsed`, `HeaderByNumber`) | `TypedDataHash(auth, domain)`, `NewNonce(rand) [32]byte` (rand passed in) |
| `facilitator` | Talk to `/verify`, `/settle`, `/supported` (D-04) | `Facilitator` interface; `HTTPClient` struct | `ClassifySettle(resp) Outcome` |
| `signer` | Hold agent keys, sign authorizations (D-21) | `Signer` interface; `EncryptedKeySigner` struct (AES-GCM) | `Seal(key, plaintext, nonce)`, `Open(...)` |
| `agent` | Agents, API keys, budgets, atomic reservation (D-11, D-12, D-20) | `Service`, `Repo` (struct over pgx) | `HashAPIKey(key) [32]byte`, `Available(b Budget) Amount` |
| `catalog` | Seeded, read-only service catalog (D-24); rows come from a migration, no write API | `Service`, `Repo` (reads only) | `Requirements(svc) x402.PaymentRequirements` |
| `policy` | Spending rules (D-22) | `Engine` (loads policy + usage, calls `Evaluate`) | `Evaluate(policy, req, usage) Decision` |
| `payment` | Buyer orchestrator and lifecycle (D-13..D-17) | `Orchestrator`, `Repo`, `SellerClient`; consumer-side interfaces `Reserver`, `Ledger`, `Events` | `Next(state, event) (State, error)`, `ClassifySellerResponse(resp) Outcome`, `BuildAuthorization(p, now)` |
| `gateway` | Seller-side x402 proxy (D-02, D-05) | `Gateway` (`Gin handler`), `Upstream` (reverse proxy) | `BuildPaymentRequired(svc)`; reuses `x402` |
| `ledger` | Double-entry journal (D-09, D-10) | `Ledger` (posts entries in a tx), `Repo` | `FundEntry`, `ReserveEntry`, `SettleEntry`, `ReleaseEntry`, `RevenueEntry`, `Balanced(entry) error` |
| `idempotency` | Key store with leases (D-15) | `Store` | `HashRequest(body) [32]byte`, `Decide(row, hash, now) Outcome` |
| `reconcile` | Resolve `UNKNOWN`, restart sweep, daily report (D-18); `reconcile-trigger` consumer (D-43) | `Reconciler`, `Sweeper`, `Reporter` (goroutine loops), `TriggerConsumer` (calls `Reconciler.ResolveOne`), `Leader` (Postgres advisory lock) | `Resolve(state, used bool, blockTime, validBefore) Event`, `DiffDay(payments, transfers) Report` |
| `outbox` | Outbox rows and relay to JetStream (D-25) | `Writer` (inserts in the caller's tx), `Relay` (claims rows, publishes via `events.Publisher`, marks published) | `NewEvent(type, payment, now) Event` (frozen payload) |
| `events` | Thin NATS JetStream wrapper (D-43): stream/consumer setup, publish with dedupe, durable pull loop | `Publisher` (struct over `jetstream.JetStream`), `Consumer` (durable, explicit ack, max 8 deliveries), `Handler` interface | `EventSubject(type) string` (`payment.settled` → `agentpay.events.payment.settled`), `MsgID(eventID) string`, `Disposition(err, numDelivered, max) Ack\|Nak\|Term` |
| `ratelimit` | Per-agent token bucket (D-42) | `Limiter` interface; `RedisLimiter` (one Lua script), `FailOpen` decorator (Redis error ⇒ allow + metric), `Memory` fake | `TokenBucket(state, now, rate, burst) (next, allowed, retryAfter)`: same math as the Lua script, table-tested against it |
| `cache` | Catalog and stats caches (D-42) | `Cache` interface; `RedisCache`, `Memory` fake; `ReadThrough` helper (miss or error ⇒ Postgres); `StatsRefresher` (the `stats` consumer: recomputes dashboard aggregates from Postgres into the cache) | `Key(parts...) string`, `TTLFor(kind) time.Duration` (catalog 60 s, stats 30 s) |
| `demo` | Sandbox demo runner (D-51); api mode, `DEMO_MODE=true` only | `Runner` (resets the demo agent through `agent.Service`, drives `POST /v1/purchases` over HTTP with the demo key, scripts `mockfacilitator` faults, reads actual outcomes from Postgres, waits for the reconciler with a deadline) | `Scenario` step lists (`Scenarios() []Scenario`: `research-agent`, `duplicate-retry`, `concurrent-burst`, `settlement-timeout`), `Check(expected, actual) []CheckResult` |
| `httpapi` | Gin routing, auth, problem+json (D-29, D-33) | `NewRouter(Deps)` (Gin engine shared by api and gateway), `HealthHandler` (`/livez`, `/readyz`), `Readiness` flag; middleware `RequestID`, `RequestLogger`, `Recovery` | `NewProblem(status, code, detail)`, `ValidRequestID`, request validators |
| `store` | pgx pool, `WithTx`, embedded migrations (D-29, D-31, D-44) | `Store` (`WithTx`, `SchemaVersion`), `Migrator` (advisory lock, checksums); `NewPool` | `ParseName(file)`; `LoadMigrations(fs)` validates order and gaps |
| `clock` | Injectable time (D-32) | `Clock` interface, `System` (UTC), `Fake` | — |
| `config` | Env parsing: `DATABASE_URL`, `AGENTPAY_MASTER_KEY`, `AGENTPAY_ADMIN_TOKEN` (required); `REDIS_URL`, `NATS_URL`, `API_ADDR` (`:8080`), `GATEWAY_ADDR` (`:8081`), `GATEWAY_PUBLIC_URL` (`http://localhost:8081`, base of each service's `gateway_url`), `GATEWAY_INTERNAL_URL` (`http://localhost:8081`, API-to-gateway URL; compose overrides to `http://agentpayd:8081`), `NETWORK` (`eip155:84532`), `FACILITATOR=mock\|public` (`mock`), `FACILITATOR_URL` (`http://mockfacilitator:9002` for mock, `https://x402.org/facilitator` for public; public is https only), `DEMO_MODE` (`false`, D-51), `LOG_LEVEL` (`info`) | `Config`, `Secret` (never prints) | `Load(lookup)`, `Config.Validate()` (rejects any network but Base Sepolia, D-06), `RedactURL` |
| `app` | Run modes (D-01) and process lifecycle: one HTTP server per api/gateway, the worker loop, D-49 shutdown order, D-44 schema readiness | `App`, `Server`, `Worker` | `ParseArgs(args) (Command, error)`, `SchemaReady(have, want)` |
| `version` | Build stamp set by `-ldflags` (`Version`, `Commit`) | — | `String()` |

The pure column is the ~30 %: no I/O, no clock, table-driven tests. Everything with I/O is a struct built by a constructor
that takes its dependencies as small interfaces (D-30). There is no DI container: `cmd/agentpayd/main.go` wires it by hand.

---

## 4. Dependency rule

**Domain code imports nothing that does I/O. Adapters implement interfaces declared by the code that uses them.**

```mermaid
flowchart BT
    subgraph Pure["Pure domain (no I/O, no clock)"]
        MON2["money"]
        X42["x402"]
        POLR["policy rules<br/>Evaluate"]
        FSM["payment state machine<br/>Next"]
        LB["ledger posting builders"]
        DSC["demo scenarios<br/>Scenario, Check"]
    end
    subgraph App["Application services (structs, own the interfaces)"]
        ORCH["payment.Orchestrator"]
        GWS["gateway.Gateway"]
        RECS["reconcile.Reconciler"]
        OBXS["outbox.Relay"]
        DRUN["demo.Runner"]
    end
    subgraph Adapters["Adapters (I/O)"]
        STA["store / *Repo (pgx)"]
        FACA["facilitator.HTTPClient"]
        EVMA["evm.USDCClient"]
        SIGA["signer.EncryptedKeySigner"]
        RDA["ratelimit.RedisLimiter,<br/>cache.RedisCache"]
        NTA["events.Publisher / Consumer"]
    end
    HTTPA["httpapi (driving adapter)"]
    MAIN["cmd/agentpayd main: wiring"]

    App --> Pure
    Adapters -. implement interfaces of .-> App
    HTTPA --> App
    MAIN --> HTTPA & App & Adapters
```

| Rule | Check |
|------|-------|
| `money` and `x402` import only the standard library (`encoding/*`, `math/big`, `errors`) | Import-allowlist test in CI (`TestPurePackagesImportNoIO`) |
| Pure files inside mixed packages (`payment/statemachine.go`, `policy/rules.go`, `ledger/postings.go`) import no `net/*`, `pgx`, `os`, `time.Now` | Same test parses those files with `go/parser` |
| Interfaces live with the consumer: `payment` declares `Reserver`, `Ledger`, `Events`, `SellerClient` | Code review |
| Exception (D-30): `facilitator.Facilitator` and `signer.Signer` live with their implementations because several packages consume them | Their concrete types are only constructed in `main` |
| Time is a parameter in pure code, a `clock.Clock` in services (D-32) | Lint: forbid `time.Now` outside `clock` |
| Money packages (`payment`, `agent`, `ledger`, `idempotency`, `gateway`) never import `ratelimit`, `cache`, `events`, `go-redis` or `nats.go` (G10, D-42) | Import-allowlist test (`TestMoneyPathImportsNoRedisOrNATS`) |
| Nothing imports `demo` except `main`, which constructs it only when `DEMO_MODE=true` (D-51); `demo` reaches money only through the public agent API and `agent.Service` | Import-allowlist test; `TestDemoRoutesAbsentWithoutDemoMode` |

---

## 5. Deployment

Two loops run the same image and the same schema (D-36). Full charts, values, Argo CD layout, Terraform and runbook:
[`deployment.md`](deployment.md); this section only shows the shape.

### 5.1 Local (docker compose, D-36)

```mermaid
flowchart LR
    subgraph Compose["docker compose (infra/compose/docker-compose.yml)"]
        APD["agentpayd all<br/>:8080 API + admin + /metrics<br/>:8081 gateway<br/>+ worker goroutines"]
        DMC["demo-merchant :9001"]
        MF["mockfacilitator :9002"]
        PGC[("postgres :5432")]
        RDC[("redis :6379")]
        NTC[("nats :4222<br/>JetStream")]
        WEBC["web :3000"]
    end
    PUB["public testnet facilitator"]
    RPC["Base Sepolia RPC"]

    APD --> PGC
    APD -.-> RDC
    APD --> NTC
    APD -->|gateway upstream| DMC
    APD -->|"FACILITATOR=mock"| MF
    APD -. "FACILITATOR=public" .-> PUB
    APD -. "reconciler (public)" .-> RPC
    APD -. "reconciler (mock): fake chain RPC" .-> MF
    WEBC --> APD
    APD -. "demo: POST /_scenario" .-> MF
```

| Service | Port (container → host) | Image | Notes |
|---------|------|-------|-------|
| `agentpayd` | 8080 → 18080, 8081 → 18081 | `apps/backend/Dockerfile` (`CMD=agentpayd`), command `all` | *Added in M1.* Every mode in one process (D-01); a one-shot `migrate` service (same image) runs `agentpayd migrate` first and `agentpayd` starts after it exits 0; healthy when `/readyz` passes on both ports; `/livez`, `/readyz`; `DEMO_MODE=true` (D-51) |
| `demo-merchant` | 9001 → 19001 | `apps/backend/Dockerfile` (`CMD=demo-merchant`) | *Added in M1.* Five canned APIs keyed by `?ticker=`, test knobs `?delay_ms=` (≤ 30000) and `?fail=1`; upstream only; never exposed to agents directly |
| `mockfacilitator` | 9002 → 19002 | `apps/backend/Dockerfile` (`CMD=mockfacilitator`) | *Added in M1.* `/verify` (real EIP-712 signature check), `/settle` (records each `(payer, nonce)` once, like the USDC contract), `/supported`; scenario switch `POST /_scenario` (D-04, D-35), bound only with `MOCKFAC_SCENARIOS=true` (compose sets it; only `ok` until M2); fake chain view `POST /rpc` (JSON-RPC: USDC `authorizationState` via `eth_call` today; `eth_getTransactionReceipt`, `eth_getBlockByNumber` in M3) so the reconciler runs unchanged in mock mode (D-04); used by `make demo` (D-51) |
| `postgres` | 5432 → 15432 | `postgres:16` | Named volume `pgdata`; healthcheck `pg_isready`; the only source of truth |
| `redis` | 6379 → 16379 | `redis:7` | No persistence (`--save "" --appendonly no`, D-42); stopping it is the Redis-outage test |
| `nats` | 4222 → 14222, monitoring 8222 → 18222 | `nats:2.15.3-alpine` with `-js -sd /data -m 8222` | JetStream file storage on named volume `natsdata` (D-43); healthcheck `/healthz`; stopping it is the NATS-outage test |
| `web` | 3000 | `apps/web/` | *Added in M5.* Calls `:8080/v1/admin` with the admin token (D-28) |

Host ports sit below 32768 so they never collide with the Linux ephemeral range on CI runners; `pr.yml` maps the
same host ports, and `config` defaults (`REDIS_URL`, `NATS_URL`) and `infra/compose/.env.example` point at them.

### 5.2 Kubernetes: kind and minimal EKS (D-44..D-50, M6)

```mermaid
flowchart LR
    subgraph Node["1 x t4g.medium Spot node (EKS) or kind"]
        API["Deployment api<br/>replicas 1"]
        GWD["Deployment gateway<br/>replicas 1"]
        WKD["Deployment worker<br/>replicas 1"]
        WEBD["Deployment web"]
        DMD["demo-merchant<br/>(+ mockfacilitator, optional)"]
        PGS[("Postgres StatefulSet<br/>gp3 5 GiB (or RDS, D-47)")]
        RDS2[("Redis, no volume")]
        NTS[("NATS (official chart)<br/>gp3 1 GiB")]
        MIG["PreSync hook Job:<br/>agentpayd migrate"]
        ARGO["Argo CD (minimal, D-50)<br/>root app → platform (wave 0) → app (wave 1)"]
    end
    SSM["SSM Parameter Store<br/>SecureString (D-48)"]
    TF["Terraform<br/>(EKS, Argo CD, Secret)"]
    SEC["Secret agentpay-secrets (D-48)"]
    OCI["GHCR: images + 2 OCI charts (D-45)"]
    GIT["git: infra/gitops/eks +<br/>values-eks.yaml"]

    API -->|"x402 over HTTP"| GWD
    GWD --> DMD
    API & GWD & WKD --> PGS
    API & WKD -.-> RDS2
    WKD --> NTS
    WEBD --> API
    MIG --> PGS
    SSM -.-> TF
    TF -. "creates" .-> SEC & ARGO
    SEC -.-> API & GWD & WKD
    OCI -. "pinned chart X.Y.Z" .-> ARGO
    GIT -. "values, Applications" .-> ARGO
```

- Two charts (D-44): `agentpay-platform` (Postgres, Redis, NATS; installed first, changes rarely) and `agentpay`
  (the app; its migrate Job is a `pre-install,pre-upgrade` hook, run by Argo CD as PreSync). The three `agentpayd`
  modes are separate Deployments of the **same image** with a different `args` (D-01, D-44). Each sets requests/limits, liveness (`/livez`, process only) and readiness
  (`/readyz`, Postgres only: a Redis or NATS outage must not pull pods out of service).
- `worker` is `replicas: 1`. During a rolling update two worker pods can overlap, so leadership work is guarded by a
  Postgres advisory lock (§6), not by the replica count.
- On EKS, **Argo CD** (installed by Terraform) syncs both charts from GHCR at a pinned version with values from git;
  a release is a merged version-bump PR, a rollback is `git revert` (D-37, D-50). CI never touches AWS or the cluster.
- The sandbox values (`values-kind.yaml`, `values-eks.yaml`) set `DEMO_MODE=true` on the `api` Deployment and enable
  `mockfacilitator`, so the Demo screen works on kind and EKS against the mock facilitator (D-51).
- No load balancer by default: `kubectl port-forward` for the app and the Argo CD UI (D-46). No ECS, no NAT gateway,
  no Secrets Manager: secret values live in SSM Parameter Store and reach the cluster only through Terraform (D-48).

Money safety does not depend on replica counts: every transition is a conditional `UPDATE ... WHERE state = $current`,
so a second instance can only lose races, not corrupt state.

---

## 6. Concurrency model

| Mode | Goroutine | Count | What it does | Coordinates via |
|------|-----------|-------|--------------|-----------------|
| api | HTTP handler (:8080) | 1 per request | Rate limit (Redis, fail-open) → idempotency → purchase orchestration **inline** in the request | Idempotency lease, conditional state updates |
| api (`DEMO_MODE`) | Demo run | 1 per `POST /v1/admin/demo/scenarios/{name}`, plus up to 50 client goroutines in `concurrent-burst` | Runs one scenario inside the admin request; its purchases are ordinary agent requests handled by the row above | `pg_try_advisory_lock(<agentpay-demo>)`: one run at a time, else `409 demo_in_progress` |
| gateway | HTTP handler (:8081) | 1 per request | verify → upstream → settle | `gateway_sales (payer, nonce)` unique row |
| worker | Leader | 1 | Holds `pg_try_advisory_lock(<agentpay-worker>)` on a dedicated connection; starts the three loops below only while held | Postgres session lock (released when the pod or connection dies) |
| worker (leader) | Reconciler | 1 | Every 10 s: resolve `UNKNOWN` payments; every 30 s and at start: restart sweep of orphaned payments | Advisory lock + lease on the idempotency row |
| worker (leader) | Daily reporter | 1 (part of reconciler loop) | Once per UTC day: chain vs ledger report; purge expired idempotency keys | Advisory lock |
| worker | Outbox relay | 1 | Every 1 s: claim unpublished rows (`FOR UPDATE SKIP LOCKED`, set a 30 s lease, commit), publish to JetStream with `Nats-Msg-Id = event_id` outside any tx, mark published in a second short tx (D-25) | Claim lease + `SKIP LOCKED` (safe with two pods during a rollout) |
| worker | Consumers `reconcile-trigger`, `stats` | 1 each | Durable pull consumers, explicit ack, max 8 deliveries (D-43) | JetStream (one delivery in flight per message across pods) + idempotency on `event_id` |
| api, gateway | Health/metrics | shares :8080 / :8081 (planned: worker serves health + `/metrics` on :8080; today worker mode has no HTTP listener) | `/livez`, `/readyz` (M0); `/metrics` added in M1 | — |

`agentpayd all` starts every row in one process. Why one worker replica plus a lock: the sweep and reconciler are
cheap and must not run twice at once (two sweeps could both mark the same `SUBMITTED` payment, harmlessly, but would
double the RPC load and the noise); the relay and consumers are already safe to run concurrently, so they do not wait for
the lock. Losing the lock connection stops the leader loops immediately.

Rules:

- **No in-memory payment state.** Postgres is the only shared state; goroutines never share mutable maps.
- **Redis and NATS are never on the money-correctness path.** No budget, idempotency, payment-state or ledger decision
  reads Redis or waits on NATS (D-12, D-42, D-43); the import test in §4 enforces it.
- **Bounded everything.** pgx pool (default 20 conns per pod), outbound `http.Client` timeouts (seller call 20 s,
  facilitator 10 s, RPC 5 s), Redis 50 ms per call, NATS publish ack 2 s, max request body 64 KiB.
- **Long calls never hold a DB transaction.** The seller call, facilitator call, RPC call and the relay's JetStream
  publish all happen between transactions (D-14, D-25); no network I/O runs while row locks are held.

### 6.1 Graceful shutdown order (SIGTERM)

Kubernetes sends SIGTERM on pod deletion, eviction, rollout and Spot reclaim, then SIGKILL after
`terminationGracePeriodSeconds`. Every step below must fit inside that grace period (chart value in
[`deployment.md`](deployment.md); it must be at least the sum of the deadlines below: 32 s in every mode). Locally,
compose's `stop_grace_period` plays the same role.

| Step | api / gateway | worker | Deadline |
|------|---------------|--------|----------|
| 1 | `/readyz` returns 503; keep serving while the Endpoints update propagates | (no traffic) | 5 s |
| 2 | `http.Server.Shutdown`: stop accepting, drain in-flight requests (equal to the 20 s seller timeout) | Stop consumers: stop fetching, finish the current message, ack or nak it; unacked messages are redelivered after AckWait | 20 s |
| 3 | Purchases still waiting at the deadline: request ctx cancels; a payment already `SUBMITTED` is written `UNKNOWN` with a detached context (`context.WithoutCancel`) | Flush relay: finish publishing and marking the current claimed batch, or leave it (the claim lease expires and it is retried); never claim a new one | within step 2 |
| 4 | — | Reconciler/sweep finish the current item; release the advisory lock | 5 s |
| 5 | Close the pgx pool, Redis and NATS clients, exit 0 | same | 2 s |

As built in M0, `internal/app` implements steps 1, 2 and 5 for api/gateway (5 s drain delay, then a 20 s
`http.Server.Shutdown`; the pool is closed on exit); the worker has no in-flight work yet and stops at once.

Anything cut off harder than this (SIGKILL at the grace deadline, OOM kill, node loss) is the crash case, covered by
[`system-design.md` §5](system-design.md#5-crash-and-failure-matrix).

---

## 7. Security

| Concern | Design | Decision |
|---------|--------|----------|
| Agent authentication | `Authorization: Bearer <key>`; key shown once, stored as SHA-256; constant-time compare on lookup by hash | D-20 |
| Operator authentication | One admin token from env, required on `/v1/admin/*`; dashboard proxies it server-side, never ships it to the browser | D-20, D-28 |
| Agent private keys | AES-256-GCM with a random 12-byte nonce per key, master key from env (`AGENTPAY_MASTER_KEY`), never logged, never returned by any API | D-21 |
| Policy cannot be bypassed | Agents never hold keys, so every signature passes `policy.Evaluate` and the budget reservation first | D-21, D-22 |
| Replay of a payment | Stored nonce (D-16) on the buyer side; unique `(payer, nonce)` on the seller side | D-16 |
| Money parsing | Canonical unit strings only, no floats; `money.Parse*` reject signs, leading zeros, > 18 digits; boundaries use `ParsePositive`/`ParseUnitsPositive` to reject zero | D-08 |
| Network | `config.Validate` rejects any chain other than `eip155:84532` | D-06 |
| Logs | `slog` JSON with IDs only; signatures and keys are redacted types | D-34 |
| Demo runner | Exists only with `DEMO_MODE=true` (sandbox config); routes sit under `/v1/admin` (admin token) and are not registered otherwise. It acts through a dedicated demo agent with its own budget (policy: $0.50 per purchase, $5.00 daily; rate-limit burst raised to 100), so it can never spend another agent's money | D-51 |
| Redis, NATS, Postgres | Reachable only inside the compose network / as ClusterIP Services; never exposed; secrets come from `agentpay-secrets` | D-46, D-48 |
| Secrets on EKS | Values in SSM Parameter Store SecureString (`/agentpay/<env>/*`); Terraform creates `agentpay-secrets`; nothing secret in git, so Argo CD never sees one. Values are in Terraform state, so the S3 state bucket is private, SSE-KMS, versioned and policy-restricted. Details: [`deployment.md`](deployment.md) | D-46, D-48 |
| Deploy path | GitOps pull: Argo CD (ClusterIP, port-forward only, no SSO, admin password rotated once) pulls public GHCR charts and git; CI holds no AWS or cluster credentials | D-37, D-50 |

---

## 8. Scaling notes

The roadmap's numbers are **test targets**, not achieved results. There is no k6 in v1 (D-07); load comes from Go
tests against `mockfacilitator` and from the demo scenarios (D-51):

| Target | How it is tested | What makes it plausible |
|--------|------------------|------------------------|
| 1,000 concurrent agents, zero overspend | `TestConcurrentReservationsNeverOverspend`; live: the `concurrent-burst` demo | One conditional `UPDATE` per reservation (D-12); row lock held for microseconds |
| 100k simulated payments, ledger balanced | Go load test (goroutines) against `mockfacilitator`, then `make audit` | Append-only inserts; indexes on `(agent_id, created_at)` |
| p95 gateway overhead < 50 ms (excluding upstream and chain) | Go benchmark with a zero-latency upstream and mock facilitator | No locks across I/O; 1-2 short transactions per request |
| Zero overspend and no lost/duplicate event with Redis or NATS stopped mid-run | Integration tests + `docker compose stop redis` / `nats` (D-35) | Neither is on the money path; outbox drains on recovery |

What scales today without code changes (defaults stay at 1, D-46):

- **api, gateway:** stateless; `replicas: 2` works because all coordination is in Postgres and the rate-limit bucket is
  shared in Redis. The single node (max 2, D-46) is the real ceiling.
- **worker:** stays at 1. A second replica is safe (advisory lock, `SKIP LOCKED`, shared durable consumers) but adds
  nothing at this load.
- **Postgres** is the bottleneck by design: the pgx pool per pod × replicas must stay under `max_connections`.

What would change after 1.0 (none of it is in v1, D-07):

- **Keys:** AWS KMS signer behind the same `Signer` interface (D-21).
- **Availability:** 3-node JetStream cluster, Redis replica, RDS Multi-AZ, a multi-AZ on-demand node group.
- **Reads:** dashboard and stats queries on a read replica; ledger balances from a materialised table.
- **Throughput:** horizontal pod autoscaling on api/gateway; more relay throughput via batched async publishes.
