# AgentPay Architecture

> Builds on [`design-decisions.md`](design-decisions.md); decision IDs (`D-xx`) refer to it and are binding.
> Behaviour (flows, state machine, crash matrix, ledger postings): [`system-design.md`](system-design.md).
> API shapes: [`api-design.md`](api-design.md). Tables: [`data-model.md`](data-model.md). Wire format:
> [`x402-protocol.md`](x402-protocol.md). Tests: [`testing.md`](testing.md). Tasks: [`../WBS.md`](../WBS.md).
> UI: [`wireframes.md`](wireframes.md).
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
| G7 | Spending rules are data, evaluated by pure functions, with a human approval step | D-22, D-23 |
| G8 | Reliable domain events and webhooks, delivered at least once | D-25, D-26 |
| G9 | One binary, one database, one `docker compose up` | D-01, D-36 |

### 1.2 Non-goals

| Non-goal | Why |
|----------|-----|
| Microservices, message brokers, Redis, SQS, Kubernetes | D-01, D-07. Postgres and goroutines cover v1 |
| Mainnet, real funds, fiat, KYC | D-06, D-07. No mainnet config path exists |
| Refunds, `upto` scheme, dynamic pricing | D-07, D-24. Fixed price per call |
| Multi-tenant auth, SSO | D-07, D-20. Single admin token, localhost sandbox |
| Non-custodial agent wallets | D-21. Custody is what puts policy in the signing path |
| Horizontal scale or HA | One instance is enough to show the engineering (§8) |

### 1.3 Fault model

| Fault | In scope | How it is handled |
|-------|----------|-------------------|
| `agentpayd` crash or `kill -9` at any line | Yes | Persist before acting (D-14); restart sweep resumes, `abandon`s (D-13) or marks `UNKNOWN` (D-17) |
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
    MCP["MCP client<br/>(Claude Desktop, etc.)"]
    MCPS["agentpay-mcp<br/>stdio JSON-RPC (D-27)"]

    subgraph AP["agentpayd (one process, D-01)"]
        BUY["Buyer broker<br/>:8080 /v1"]
        ADM["Admin API<br/>:8080 /admin/v1"]
        GW["Seller gateway<br/>:8081"]
        WK["Workers<br/>reconciler, outbox"]
    end

    DM["demo-merchant :9001<br/>paid upstream APIs"]
    FAC["Facilitator<br/>public testnet or mockfacilitator :9002"]
    CHAIN[("Base Sepolia<br/>USDC (EIP-3009)")]
    PG[("PostgreSQL 16")]
    WEB["Dashboard (Next.js) :3000"]
    HOOK["Webhook consumers"]

    AG -->|"POST /v1/purchases<br/>Bearer key"| BUY
    MCP --> MCPS -->|HTTP| BUY
    BUY -->|"x402 over HTTP<br/>PAYMENT-SIGNATURE"| GW
    GW -->|forward| DM
    GW -->|"/verify, /settle"| FAC
    FAC -->|transferWithAuthorization| CHAIN
    WK -->|"authorizationState (RPC)"| CHAIN
    AP --- PG
    WEB -->|"admin token"| ADM
    WK -->|"HMAC POST"| HOOK
```

The broker calls the gateway **over HTTP**, even when both run in the same process. The two roles share no state except
the catalog (D-02), so the buyer works against any x402 V2 seller and the gateway works for any x402 V2 buyer.

---

## 3. Component view of `agentpayd`

```mermaid
flowchart TB
    subgraph HTTP["internal/httpapi (handlers, auth, problem+json)"]
        H1["/v1 agent routes"]
        H2["/admin/v1 operator routes"]
    end
    GWP["internal/gateway<br/>x402 reverse proxy"]

    PAY["internal/payment<br/>orchestrator + state machine"]
    POL["internal/policy<br/>rules + engine"]
    IDEM["internal/idempotency"]
    AGT["internal/agent<br/>agents, keys, budgets"]
    CAT["internal/catalog"]
    LED["internal/ledger"]
    REC["internal/reconcile"]
    OBX["internal/outbox"]

    SIG["internal/signer"]
    FACC["internal/facilitator"]
    EVM["internal/evm"]
    X4["internal/x402 (pure)"]
    MON["internal/money (pure)"]
    ST["internal/store<br/>pgx pool, WithTx, migrations"]
    CLK["internal/clock"]

    H1 --> PAY & IDEM & CAT & AGT
    H2 --> AGT & CAT & PAY & OBX & REC
    PAY --> POL & AGT & LED & IDEM & SIG & X4 & OBX
    GWP --> CAT & FACC & X4 & LED
    REC --> EVM & LED & OBX & AGT
    SIG --> EVM
    FACC --> X4
    PAY & GWP & REC & OBX & AGT & LED & IDEM --> ST
    POL & LED & X4 & AGT --> MON
```

### 3.1 Package responsibilities (D-30: ~70 % OOP, ~30 % functional)

| Package | Responsibility | OOP types (structs / interfaces) | Pure functions |
|---------|----------------|----------------------------------|----------------|
| `money` | Atomic USDC amounts (D-08) | — | `Parse(s) (Amount, error)`, `Amount.String()`, `Add`, `Sub` (overflow-checked) |
| `x402` | V2 wire types and header codec (D-03) | `PaymentRequired`, `PaymentRequirements`, `PaymentPayload`, `SettlementResponse` (value types) | `EncodeHeader(v)`, `DecodeHeader(s)`, `MatchRequirements(req, payload) error` |
| `evm` | EIP-712 hashing, EIP-3009 authorization, USDC RPC (D-16, D-18) | `USDCClient` (struct; `AuthorizationState`, `FindAuthorizationUsed`, `HeaderByNumber`) | `TypedDataHash(auth, domain)`, `NewNonce(rand) [32]byte` (rand passed in) |
| `facilitator` | Talk to `/verify`, `/settle`, `/supported` (D-04) | `Facilitator` interface; `HTTPClient` struct | `ClassifySettle(resp) Outcome` |
| `signer` | Hold agent keys, sign authorizations (D-21) | `Signer` interface; `EncryptedKeySigner` struct (AES-GCM) | `Seal(key, plaintext, nonce)`, `Open(...)` |
| `agent` | Agents, API keys, budgets, atomic reservation (D-11, D-12, D-20) | `Service`, `Repo` (struct over pgx) | `HashAPIKey(key) [32]byte`, `Available(b Budget) Amount` |
| `catalog` | Marketplace services (D-24) | `Service`, `Repo` | `Requirements(svc) x402.PaymentRequirements` |
| `policy` | Spending rules (D-22) | `Engine` (loads policy + usage, calls `Evaluate`) | `Evaluate(policy, req, usage) Decision` |
| `payment` | Buyer orchestrator and lifecycle (D-13..D-17) | `Orchestrator`, `Repo`, `SellerClient`; consumer-side interfaces `Reserver`, `Ledger`, `Events` | `Next(state, event) (State, error)`, `ClassifySellerResponse(resp) Outcome`, `BuildAuthorization(p, now)` |
| `gateway` | Seller-side x402 proxy (D-02, D-05) | `Gateway` (`http.Handler`), `Upstream` (reverse proxy) | `BuildPaymentRequired(svc)`; reuses `x402` |
| `ledger` | Double-entry journal (D-09, D-10) | `Ledger` (posts entries in a tx), `Repo` | `FundEntry`, `ReserveEntry`, `SettleEntry`, `ReleaseEntry`, `RevenueEntry`, `Balanced(entry) error` |
| `idempotency` | Key store with leases (D-15) | `Store` | `HashRequest(body) [32]byte`, `Decide(row, hash, now) Outcome` |
| `reconcile` | Resolve `UNKNOWN`, restart sweep, daily report (D-18) | `Reconciler`, `Sweeper`, `Reporter` (goroutine loops) | `Resolve(state, used bool, blockTime, validBefore) Event`, `DiffDay(payments, transfers) Report` |
| `outbox` | Outbox rows and webhook delivery (D-25, D-26) | `Writer`, `Dispatcher`, `WebhookClient` | `Sign(secret, ts, body) string`, `NextAttempt(n, now, jitter) time.Time` |
| `httpapi` | Routing, auth, problem+json (D-33) | `Server`, middleware structs | `Problem(code, detail)`, request validators |
| `store` | pgx pool, `WithTx`, embedded migrations (D-31) | `DB`, `Tx`, `Migrator` | — |
| `clock` | Injectable time (D-32) | `Clock` interface, `Real`, `Fake` | — |
| `config` | Env parsing, mode switch (`FACILITATOR=public\|mock`) | `Config` | `Validate(cfg) error` (rejects any non-testnet chain ID, D-06) |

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
    end
    subgraph App["Application services (structs, own the interfaces)"]
        ORCH["payment.Orchestrator"]
        GWS["gateway.Gateway"]
        RECS["reconcile.Reconciler"]
        OBXS["outbox.Dispatcher"]
    end
    subgraph Adapters["Adapters (I/O)"]
        STA["store / *Repo (pgx)"]
        FACA["facilitator.HTTPClient"]
        EVMA["evm.USDCClient"]
        SIGA["signer.EncryptedKeySigner"]
        WHA["outbox.WebhookClient"]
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

---

## 5. Deployment

### 5.1 Local (docker compose, D-36)

```mermaid
flowchart LR
    subgraph Compose["docker compose (deploy/docker-compose.yml)"]
        APD["agentpayd<br/>:8080 API + admin + /metrics<br/>:8081 gateway"]
        DMC["demo-merchant :9001"]
        MF["mockfacilitator :9002"]
        PGC[("postgres :5432")]
        WEBC["web :3000"]
        GRA["grafana :3001 + tempo (M6)"]
    end
    PUB["public testnet facilitator"]
    RPC["Base Sepolia RPC"]

    APD --> PGC
    APD -->|gateway upstream| DMC
    APD -->|"FACILITATOR=mock"| MF
    APD -. "FACILITATOR=public" .-> PUB
    APD -. reconciler .-> RPC
    WEBC --> APD
    GRA -. scrape / traces .-> APD
```

| Service | Port | Image | Notes |
|---------|------|-------|-------|
| `agentpayd` | 8080, 8081 | built from `cmd/agentpayd` | Runs migrations on start; `/livez`, `/readyz` |
| `demo-merchant` | 9001 | `cmd/demo-merchant` | Upstream only; never exposed to agents directly |
| `mockfacilitator` | 9002 | `cmd/mockfacilitator` | Fault script via `POST /_faults` (D-04, D-35) |
| `postgres` | 5432 | `postgres:16` | Named volume |
| `web` | 3000 | `web/` | Calls `:8080/admin/v1` with the admin token (D-28) |
| `grafana` (+ Tempo, Prometheus) | 3001 | upstream images | M6 only (D-34) |

### 5.2 Optional AWS (D-38, M6, not required for v1.0)

```mermaid
flowchart LR
    ALB["ALB (HTTPS)"] --> T["ECS Fargate service<br/>desiredCount = 1<br/>task: agentpayd + demo-merchant"]
    T --> RDS[("RDS Postgres 16")]
    T --> SM["Secrets Manager<br/>master key, admin token, DB URL"]
    T -. RPC / facilitator .-> EXT["Base Sepolia RPC,<br/>public facilitator"]
```

`desiredCount = 1` because the restart sweep (§6) assumes a single owner. Money safety does not depend on it: every
transition is a conditional `UPDATE ... WHERE state = $current`, so a second instance can only lose races, not corrupt state.

---

## 6. Concurrency model

| Goroutine | Count | What it does | Coordinates via |
|-----------|-------|--------------|-----------------|
| HTTP handler (API :8080) | 1 per request | Purchase orchestration runs **inline** in the request | Idempotency lease, conditional state updates |
| HTTP handler (gateway :8081) | 1 per request | verify → upstream → settle | `gateway_sales (payer, nonce)` unique row |
| Reconciler | 1 | Every 10 s: resolve `UNKNOWN` payments; every 30 s: restart sweep of orphaned payments | Lease on the idempotency row |
| Daily reporter | 1 (part of reconciler loop) | Once per UTC day: chain vs ledger report; purge expired idempotency keys | — |
| Outbox dispatcher | 1 | Every 1 s: claim rows `FOR UPDATE SKIP LOCKED`, deliver webhooks | Row lease (`locked_until`) |
| Metrics server | shares :8080 | `/metrics` | — |

Rules:

- **No in-memory payment state.** Postgres is the only shared state; goroutines never share mutable maps.
- **Bounded everything.** pgx pool (default 20 conns), outbound `http.Client` timeouts (seller call 20 s, facilitator 10 s,
  webhook 5 s, RPC 5 s), max request body 64 KiB.
- **Long calls never hold a DB transaction.** The seller call, facilitator call, RPC call and webhook POST all happen
  between transactions (D-14).

### 6.1 Graceful shutdown order (SIGTERM)

| Step | Action | Deadline |
|------|--------|----------|
| 1 | `/readyz` returns 503 so the load balancer stops sending traffic | immediate |
| 2 | `http.Server.Shutdown` on :8080 and :8081: stop accepting, drain in-flight requests | 25 s |
| 3 | In-flight purchases still waiting at the deadline: request ctx cancels; a payment already `SUBMITTED` is written `UNKNOWN` with a detached context (`context.WithoutCancel`) | within step 2 |
| 4 | Cancel the worker context; reconciler and dispatcher finish the current item and return | 5 s |
| 5 | Close the pgx pool, flush OpenTelemetry, exit 0 | 2 s |

Anything cut off harder than this (e.g. `kill -9`) is the crash case, covered by
[`system-design.md` §5](system-design.md#5-crash-and-failure-matrix).

---

## 7. Security

| Concern | Design | Decision |
|---------|--------|----------|
| Agent authentication | `Authorization: Bearer <key>`; key shown once, stored as SHA-256; constant-time compare on lookup by hash | D-20 |
| Operator authentication | One admin token from env, required on `/admin/v1/*`; dashboard proxies it server-side, never ships it to the browser | D-20, D-28 |
| Agent private keys | AES-256-GCM with a random 12-byte nonce per key, master key from env (`AGENTPAY_MASTER_KEY`), never logged, never returned by any API | D-21 |
| Policy cannot be bypassed | Agents never hold keys, so every signature passes `policy.Evaluate` and the budget reservation first | D-21, D-22 |
| Webhooks | `HMAC-SHA256(secret, timestamp + "." + body)` header; consumers check the 5-minute timestamp window and dedupe on event ID | D-26 |
| Replay of a payment | Stored nonce (D-16) on the buyer side; unique `(payer, nonce)` on the seller side | D-16 |
| Money parsing | Decimal strings only, no floats; reject negative, zero and > `int64` | D-08 |
| Network | `config.Validate` rejects any chain other than `eip155:84532` | D-06 |
| Logs | `slog` JSON with IDs only; signatures, keys and webhook secrets are redacted types | D-34 |

---

## 8. Scaling notes

The roadmap's numbers are **test targets** for M6, not achieved results:

| Target | How it is tested | What makes it plausible |
|--------|------------------|------------------------|
| 1,000 concurrent agents, zero overspend | `TestConcurrentReservationsNeverOverspend` + k6 | One conditional `UPDATE` per reservation (D-12); row lock held for microseconds |
| 100k simulated payments, ledger balanced | k6 against `mockfacilitator`, then `make audit` | Append-only inserts; indexes on `(agent_id, created_at)` |
| p95 gateway overhead < 50 ms (excluding upstream and chain) | k6 with a zero-latency upstream and mock facilitator | No locks across I/O; 1-2 short transactions per request |

What would change after 1.0 (none of it is in v1, D-07):

- **Keys:** AWS KMS signer behind the same `Signer` interface (D-21).
- **Rate limits:** per-agent token bucket in Redis once there is more than one instance.
- **Reads:** dashboard and stats queries on a read replica; ledger balances from a materialised table.
- **Workers:** more than one instance needs leader election (Postgres advisory lock) for the sweep.
- **Events:** outbox relay to a broker only if webhook fan-out outgrows one goroutine.
