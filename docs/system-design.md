# AgentPay System Design: Behaviour

> Builds on [`design-decisions.md`](design-decisions.md) (`D-xx`, binding). Components and deployment:
> [`architecture.md`](architecture.md). Endpoints and error codes: [`api-design.md`](api-design.md). Tables and
> constraints: [`data-model.md`](data-model.md). Wire format: [`x402-protocol.md`](x402-protocol.md). Tests:
> [`testing.md`](testing.md).
>
> Notation: amounts are `money.Amount` in atomic USDC units (D-08). `validBefore = now + 120 s` (D-19). Seller call
> timeout 20 s, idempotency lease 60 s. Timing values are defaults.

---

## 1. Seller-side gateway flow (D-05)

```mermaid
sequenceDiagram
    autonumber
    participant B as Buyer (broker or any x402 client)
    participant G as Gateway :8081
    participant DB as Postgres
    participant F as Facilitator
    participant U as Upstream (demo-merchant)
    participant C as Base Sepolia

    B->>G: GET /gw/market/quote
    G->>G: catalog lookup, BuildPaymentRequired(svc)
    G-->>B: 402 + PAYMENT-REQUIRED: base64(PaymentRequired)
    B->>G: GET /gw/market/quote + PAYMENT-SIGNATURE: base64(PaymentPayload)
    G->>G: DecodeHeader, MatchRequirements (pure)
    G->>DB: INSERT gateway_sales (payer, nonce) status=verifying
    alt duplicate (payer, nonce)
        G-->>B: 409 payment_in_use (no PAYMENT-RESPONSE)
    end
    G->>F: POST /verify
    alt invalid, or facilitator 5xx / timeout
        G-->>B: 402 + PAYMENT-REQUIRED (or 503 facilitator_unavailable), no PAYMENT-RESPONSE
    end
    G->>U: forward request
    alt upstream non-2xx or timeout
        G-->>B: 502 upstream_failed, no settle, no PAYMENT-RESPONSE
    end
    G->>F: POST /settle
    F->>C: transferWithAuthorization
    alt settle success
        F-->>G: success, transaction
        G->>DB: tx: gateway_sales=settled + RevenueEntry (ledger)
        G-->>B: 200 + upstream body + PAYMENT-RESPONSE (success)
    else settle failure, 5xx or timeout
        G-->>B: 402 + PAYMENT-RESPONSE (success=false) - upstream body withheld
    end
```

Gateway rules:

- **G-1:** every response produced *after* `/settle` was called carries `PAYMENT-RESPONSE`. A response without it means
  settle was never called. The buyer relies on this (§2.2).
- **G-2:** the `(payer, nonce)` row stops two concurrent copies of one signature from both reaching the upstream.
- **G-3:** a crash between settle and the revenue commit loses one revenue entry; the daily report (§6.3) flags it.

---

## 2. Buyer-side purchase flow

### 2.1 Happy path and branches

```mermaid
sequenceDiagram
    autonumber
    participant A as Agent
    participant H as httpapi
    participant R as ratelimit (Redis)
    participant I as idempotency
    participant O as payment.Orchestrator
    participant DB as Postgres
    participant S as Signer
    participant G as Seller gateway

    A->>H: POST /v1/purchases {service_id} + Idempotency-Key + Bearer
    H->>R: Allow(agent_id)  (token bucket, one Lua call, 50 ms timeout)
    alt bucket empty
        R-->>A: 429 rate_limited + Retry-After (no key row, no payment)
    else Redis error / timeout
        R-->>H: allow (fail open: log + ratelimit_fail_open_total)
    end
    H->>I: Begin(agent, key, sha256(body))
    alt completed / conflict / in progress
        I-->>A: replay stored response / 409 idempotency_conflict / 409 request_in_progress
    end
    O->>DB: tx: INSERT payment CREATED, link idempotency row
    O->>DB: read policy and usage inside reservation transaction
    break deny (agent_paused / per_tx_max / daily_limit)
        O->>DB: tx: CREATED→DENIED and complete key (422 policy_denied)
    end
    O->>DB: tx: CREATED→APPROVED→RESERVED, UPDATE budgets (D-12), ReserveEntry
    break UPDATE affected 0 rows
        O->>DB: rollback; tx: CREATED→DENIED (insufficient_budget)
    end
    O->>G: GET resource (unpaid probe)
    G-->>O: 402 PAYMENT-REQUIRED
    O->>O: Validate terms against the catalog purchase
    O->>DB: tx: persist nonce and authorization window while RESERVED
    O->>S: Sign(TransferWithAuthorization{nonce, validBefore})
    O->>DB: tx: RESERVED→SIGNED, store signature
    O->>DB: tx: SIGNED→SUBMITTED   (committed before the call, D-14)
    O->>G: GET resource + PAYMENT-SIGNATURE
    G-->>O: response
    O->>O: ClassifySellerResponse (§2.2)
    alt settled
        O->>DB: tx: →SETTLED, SettleEntry, budgets reserved→spent, tx hash, outbox payment.settled, complete key (200 + body)
    else failed
        O->>DB: tx: →FAILED, ReleaseEntry, budgets reserved−=amt, outbox payment.failed, complete key
    else unknown
        O->>DB: tx: →UNKNOWN, outbox payment.unknown (reservation kept, D-17)
    end
    O-->>A: result
```

Rate limiting (D-42) runs after authentication and **before** idempotency, so a limited request leaves no trace: no
key row, no payment, and the agent may retry the same key later. It is a load guard, not a money control: when Redis is
unreachable the limiter **fails open** and the D-12 budget still caps spend. Nothing after this step touches Redis.

The probe runs **before** the payment row exists, so a mismatch creates no payment (D-24). `APPROVED` and `RESERVED`
commit in **one** transaction; a failed reservation rolls it back and records `CREATED → DENIED` (`insufficient_budget`)
instead (D-13). The nonce, `validAfter` and `validBefore` are stored in that same transaction, before any signing
(D-16, D-19).

### 2.2 Classifying the seller response

| Seller response | Meaning | Outcome |
|-----------------|---------|---------|
| `2xx` + `PAYMENT-RESPONSE` success with `transaction` | Settled | `settle_ok` → `SETTLED` |
| `402`, `413`, `502`, or `503` with `X-AgentPay-Settlement-Skipped` matching the signed nonce and no `PAYMENT-RESPONSE` | The internal gateway stopped before settlement and retained the nonce | `settle_rejected` → `FAILED` |
| Bare `402` or a nonce replay rejection | An earlier attempt could already have reached settlement | `outcome_unknown` → `UNKNOWN` |
| `402` + `PAYMENT-RESPONSE` success=false | Settle attempted; the tx may still land (D-17) | `outcome_unknown` → `UNKNOWN` |
| Timeout, connection reset, any other status | Cannot know | `outcome_unknown` → `UNKNOWN` |

The broker preserves the hold whenever settlement is unclear. The short authorization window bounds the time before
chain evidence can establish expiry (D-17, D-19).

---

## 3. Payment state machine (D-13)

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> APPROVED: policy_allow
    CREATED --> DENIED: policy_deny / insufficient_budget
    APPROVED --> RESERVED: reserve
    RESERVED --> SIGNED: sign
    SIGNED --> SUBMITTED: submit
    RESERVED --> FAILED: abandon (sweep)
    SIGNED --> FAILED: abandon (sweep)
    SUBMITTED --> SETTLED: settle_ok
    SUBMITTED --> FAILED: settle_rejected
    SUBMITTED --> UNKNOWN: outcome_unknown
    UNKNOWN --> SETTLED: chain_used (reconciler)
    UNKNOWN --> FAILED: chain_expired_unused (reconciler)
    DENIED --> [*]
    SETTLED --> [*]
    FAILED --> [*]
```

```go
// package payment — pure, no I/O (D-13, D-30)
type State string // CREATED, APPROVED, DENIED, RESERVED, SIGNED, SUBMITTED, SETTLED, FAILED, UNKNOWN
type Event string

var ErrIllegalTransition = errors.New("payment: illegal transition")
var ErrTerminal = errors.New("payment: terminal state")

func Next(s State, e Event) (State, error)
```

| State | Event | Next | Side effect (same tx unless noted) | Triggered by |
|-------|-------|------|------------------------------------|--------------|
| `CREATED` | `policy_allow` | `APPROVED` | none; commits with `reserve` in one tx | Orchestrator |
| `CREATED` | `policy_deny` | `DENIED` | outbox `payment.denied`; complete key `422 policy_denied` | Orchestrator |
| `CREATED` | `insufficient_budget` | `DENIED` | outbox `payment.denied`; complete key `422 insufficient_budget` | Orchestrator |
| `APPROVED` | `reserve` | `RESERVED` | `UPDATE budgets` (D-12) + `ReserveEntry`; store nonce, `validAfter`, `validBefore` together (D-19) | Orchestrator |
| `RESERVED` | `sign` | `SIGNED` | store signature (computed *before* this tx) | Orchestrator / sweep |
| `RESERVED` | `abandon` | `FAILED` | `ReleaseEntry`, budgets, outbox `payment.failed`, complete key | Restart sweep only (§6.1) |
| `SIGNED` | `abandon` | `FAILED` | same as above; the signature never left the process (D-14) | Restart sweep only (§6.1) |
| `SIGNED` | `submit` | `SUBMITTED` | none; commit **before** the seller call (D-14) | Orchestrator / sweep |
| `SUBMITTED` | `settle_ok` | `SETTLED` | `SettleEntry`, budgets, tx hash, outbox `payment.settled`, complete key | Orchestrator |
| `SUBMITTED` | `settle_rejected` | `FAILED` | `ReleaseEntry`, budgets, outbox `payment.failed`, complete key | Orchestrator |
| `SUBMITTED` | `outcome_unknown` | `UNKNOWN` | outbox `payment.unknown`; reservation **kept** (D-17) | Orchestrator / sweep / shutdown |
| `UNKNOWN` | `chain_used` | `SETTLED` | as `settle_ok`; tx hash from `AuthorizationUsed` log | Reconciler only |
| `UNKNOWN` | `chain_expired_unused` | `FAILED` | as `settle_rejected` | Reconciler only |
| `DENIED` / `SETTLED` / `FAILED` | any | — | `ErrTerminal` | — |
| any other pair | — | — | `ErrIllegalTransition` | — |

There is no approval step (D-23 removed): policy either allows or denies, so `CREATED` never waits on a person.
Every write is `UPDATE payments SET state = $next WHERE id = $id AND state = $cur`; zero rows means another actor moved
the payment first, and the caller aborts. Each transition also appends a `payment_events` row for the timeline.

---

## 4. Idempotency (D-15)

Keys are scoped per agent: primary key `(agent_id, key)`. The row stays `in_progress` until the payment is terminal, so
a retry can resume an orphaned payment instead of replaying a stale `202`.

```text
Begin(agent, key, body):
  h := sha256(body)
  tx:
    inserted := INSERT idempotency_keys(agent, key, h, status='in_progress',
                  lease_token=rand, locked_until=now+60s, expires_at=now+7d)
                ON CONFLICT DO NOTHING
    if inserted: return Acquired{token, payment=nil}             // first request
    row := SELECT ... WHERE (agent, key) FOR UPDATE
    if row.request_hash != h:     return 409 idempotency_conflict
    if row.status == 'completed': return Replay(row.status_code, row.body)
    if row.locked_until > now:    return 409 request_in_progress,
                                         Retry-After = ceil(row.locked_until - now)
    UPDATE SET lease_token=rand, locked_until=now+60s            // take over expired lease
    return Acquired{token, payment=row.payment_id}               // resume from stored state

Resume(payment):  // same orchestrator code, driven by the stored state
  CREATED                             -> evaluate policy / continue
  RESERVED | SIGNED                   -> sign (same nonce) / submit stored authorization;
                                         sweep abandons instead if the window is too short (§6.1)
  SUBMITTED (lease had expired)       -> outcome_unknown -> UNKNOWN (never re-send)
  UNKNOWN                             -> 202 {status: UNKNOWN}; no new payment (D-17)
  terminal                            -> complete key, replay

Complete(token, code, body):  // inside the terminal-transition tx
  UPDATE ... SET status='completed', status_code, body WHERE lease_token = token
  zero rows -> rollback (someone else owns the key now)
```

The lease (60 s) is longer than the seller timeout (20 s), so a live request never loses its lease. The purge in the
daily job deletes `completed` rows past `expires_at`; `in_progress` rows are never purged.

---

## 5. Crash and failure matrix

"Resume" means: an agent retry with the same key, or the restart sweep (§6.1), drives the payment forward from its stored
state using the same code path. Budget figures assume `amt` is the price.

| # | Fault point | State left | Recovery | Why no double charge | Why no overspend |
|---|-------------|------------|----------|----------------------|------------------|
| 1 | Crash before the payment row commits | none (key row `in_progress`) | Retry after lease expiry starts fresh | Nothing signed | Nothing reserved |
| 2 | Crash after `CREATED`, before reserve | `CREATED` | Resume: re-evaluate policy, reserve | Nothing signed | Nothing reserved yet; reserve is one atomic tx |
| 3 | Crash after `RESERVED`, before signing | `RESERVED`, nonce stored | Resume: sign with the **stored** nonce and window (D-19); sweep `abandon`s if the window is too short | One nonce per payment (D-16) | `amt` is held in `reserved` and counts against the limit |
| 4 | Crash after signing, before `SIGNED` commits | `RESERVED` | Same as 3; the lost signature never left the process | Re-signing the same authorization; same nonce ⇒ at most one transfer | Held |
| 5 | Crash after `SIGNED` | `SIGNED` | Resume: commit `SUBMITTED`, send the stored authorization; or sweep `abandon`s if the window is too short | Same bytes, same nonce | Held |
| 6 | Crash after `SUBMITTED`, before any response | `SUBMITTED` | Sweep: `outcome_unknown` → `UNKNOWN`; reconciler decides from chain | The authorization is **never re-sent** from `SUBMITTED`/`UNKNOWN`; the chain accepts the nonce once | Held until chain proves the outcome |
| 7 | Settle succeeded, crash before the `SETTLED` tx commits | `SUBMITTED` (tx rolled back) | Sweep → `UNKNOWN` → reconciler sees nonce used → `SETTLED` with tx hash from log | One on-chain transfer, recorded once | Held, then moved to `spent` |
| 8 | Facilitator 5xx / timeout at **verify** | `SUBMITTED` → `FAILED` | Gateway returns `503` without `PAYMENT-RESPONSE`; release | Settle never called (G-1) | Released |
| 9 | Facilitator 5xx / timeout at **settle** | `SUBMITTED` → `UNKNOWN` | `402` + failure `PAYMENT-RESPONSE`; reconciler | Nonce single-use; not re-sent | Held (D-17) |
| 10 | Seller call times out (20 s) | `SUBMITTED` → `UNKNOWN` | Reconciler | Not re-sent | Held |
| 11 | Upstream returns 500 | `SUBMITTED` → `FAILED` | Gateway skips settle (D-05), returns `502 upstream_failed`; release | Settle never called | Released |
| 12 | Agent retries while the first request is still running | unchanged | `409 request_in_progress` + `Retry-After` | Second request never reaches the orchestrator | — |
| 13 | Two simultaneous first requests, same key | one wins the `INSERT` | Loser gets `409 request_in_progress` (same body) or `409 idempotency_conflict` (different body) | Primary key on `(agent_id, key)` | — |
| 14 | Retry after completion | terminal | Stored response replayed | No new payment | — |
| 15 | Retry, same key, payment `UNKNOWN` | `UNKNOWN` | `202 {status: UNKNOWN}` | No new payment (D-17) | — |
| 16 | Agent sends a **new** key after `UNKNOWN` | new payment | Normal flow, new nonce | A deliberate second purchase, not a duplicate | D-12 counts the still-held `UNKNOWN` reservation |
| 17 | N concurrent purchases (different keys) exceed budget | some `DENIED` | `422 insufficient_budget` | — | Conditional `UPDATE` (D-12) admits only what fits |
| 18 | Chain RPC down or lagging | `UNKNOWN` | Reconciler retries; never fails without proof | — | Release needs a block with `timestamp ≥ validBefore` showing the nonce unused (§6.2) |
| 19 | Postgres down mid-request | last committed state | Request fails `503`; sweep resumes | As rows 2-7 | As rows 2-7 |
| 20 | SIGTERM with a purchase in flight | `SUBMITTED` → `UNKNOWN` | Written with a detached context during shutdown | Not re-sent | Held |
| 21 | Orphaned `RESERVED`/`SIGNED` found after `validBefore − now` < 30 s | `RESERVED`/`SIGNED` → `FAILED` | Sweep `abandon` (D-13); key completed with `failed` | Nothing left the process: `SUBMITTED` is durable before any send (D-14), and the authorization expires unused | Released by `ReleaseEntry` |
| 22 | Redis down | unchanged | Rate limiter fails open (log + `ratelimit_fail_open_total`); catalog/stats caches read Postgres; recovers by itself | Redis holds no payment, key or nonce state (D-42) | Budget lives only in Postgres (D-12) |
| 23 | NATS down | payments proceed normally; outbox rows stay `published_at IS NULL` | Relay retries every tick; `outbox_oldest_unpublished_seconds` alerts; drains in order on recovery; `UNKNOWN` resolved by polling (D-18) | The payment path never waits on NATS (D-43) | Same |
| 24 | Relay crash after JetStream ack, before the mark-published tx commits | row still unpublished, claim lease set | The lease expires; the next claim republishes with the same `Nats-Msg-Id`; inside the 2-min window JetStream drops it (`PubAck.Duplicate`) and the row is marked; outside it, consumers dedupe on `event_id` (§9) | Events never move money | — |
| 25 | Consumer crash before ack | message unacked | Redelivered after AckWait (≤ 8 deliveries); handler is idempotent on `event_id` (§9) | Events never move money; `reconcile-trigger` re-reads state, `stats` recomputes from Postgres | — |
| 26 | Worker pod rescheduled mid-reconcile (eviction, Spot reclaim) | last committed state | Advisory lock drops with the connection; the new pod takes it, runs the start-up sweep and the next reconcile tick. A half-done resolve rolled back; `WHERE state='UNKNOWN'` stops a double resolve | Resolve never sends anything; it only reads the chain | Release still needs chain proof (§6.2) |
| 27 | api pod killed mid-purchase (eviction, rollout, Spot reclaim) | depends on the line reached | SIGTERM within the grace period ⇒ row 20; SIGKILL / node loss ⇒ rows 1-7 by state; the worker sweep resumes. A gateway pod killed after settle, before its commit ⇒ G-3 | As rows 1-7, 20 | As rows 1-7, 20 |

Known v1 limitation: in rows 7 and 9-10 the agent paid but may not get the upstream body (the payment ends `SETTLED`
without a stored response). There are no refunds (D-07); the timeline shows the tx hash.

---

## 6. Reconciliation (D-18)

The sweep, the `UNKNOWN` resolver and the daily report run in **worker** mode only, and only while that pod holds the
worker advisory lock ([`architecture.md` §6](architecture.md#6-concurrency-model)).

### 6.1 Restart sweep (at worker startup and every 15 seconds)

Workers list a bounded batch of expired processing leases. Acquiring each key fences other workers and API
requests. The submission transaction extends the winning lease before changing the state to `SUBMITTED`, so a
live request has time to persist its settlement response.

```text
for p in payments where state in (CREATED, RESERVED, SIGNED, SUBMITTED)
                    and key.locked_until < now:
  if not TakeLease(p.key): continue
  if p.state == SUBMITTED: transition(p, outcome_unknown)    // never re-send (D-17)
  elif p.state in (RESERVED, SIGNED) and p.validBefore - now < 30s:
      transition(p, abandon)                                 // FAILED + ReleaseEntry (D-13)
  else: orchestrator.Resume(p)                               // stores response for replay

// 30 s = seller timeout (20 s) + margin: too little time left to submit and settle safely.
```

### 6.2 Resolving `UNKNOWN` (every 10 s, plus on `payment.unknown` via the `reconcile-trigger` consumer, §9)

`transferWithAuthorization` reverts once `block.timestamp ≥ validBefore`, so "unused at a block past `validBefore`" is
proof that the transfer can never happen.

```text
for p in payments where state = UNKNOWN order by updated_at limit 100:
  head := evm.HeaderByNumber(latest - confirmations)      // confirmations = 2, absorbs RPC lag
  used := evm.AuthorizationState(usdc, p.payer, p.nonce, at=head.Number)
  switch Resolve(used, head.Time, p.validBefore):          // pure
    case chain_used:
      tx := evm.FindAuthorizationUsed(p.payer, p.nonce, fromBlock=p.submitted_block_hint)  // may be nil
      store.WithTx: Next(UNKNOWN, chain_used); SettleEntry; budgets; tx_hash=tx;
                    outbox payment.settled                 // UPDATE ... WHERE state='UNKNOWN'
    case chain_expired_unused:                            // !used && head.Time >= validBefore
      store.WithTx: Next(UNKNOWN, chain_expired_unused); ReleaseEntry; budgets; outbox payment.failed
    default:                                              // !used && still valid
      p.next_check_at = now + 10s
  on RPC error: log, metric reconcile_rpc_errors_total, try next tick
```

### 6.3 Daily report (00:10 UTC)

| Check | Source | Alert if |
|-------|--------|----------|
| Every buyer `SETTLED` payment has an on-chain `AuthorizationUsed(payer, nonce)` | `eth_getLogs` over the day's block range | Settled without a transfer |
| Every `AuthorizationUsed` from an agent wallet maps to a `SETTLED` payment | Same | Transfer for a `FAILED`/missing payment (**critical**: a release was wrong) |
| Amounts match `payments.amount` | `Transfer` log value | Mismatch |
| Seller `settled` rows have a `RevenueEntry` (G-3) | `gateway_sales` vs ledger | Missing revenue |
| Ledger audit (INV-1, INV-2) | SQL | Any non-zero difference |

The result is stored in `reconciliation_runs` / `reconciliation_results` ([`data-model.md`](data-model.md)) and logged;
any mismatch also increments `agentpay_reconcile_mismatches_total`. `make audit` runs the same SQL checks on demand.

---

## 7. Ledger postings (D-09, D-10)

**Sign convention:** a posting is a signed `money.Amount`. **Positive increases the account, negative decreases it**;
a movement of `amt` from A to B posts `−amt` on A and `+amt` on B. Account balance = sum of its postings. Every entry sums
to zero, so `treasury` goes negative by exactly the total funded.

Budget meaning (D-11): `limit` = total funded; funding raises it, so `limit − reserved − spent = balance(available)`.

| Movement | Trigger | Account | Posting | Budget counters (same tx) |
|----------|---------|---------|---------|---------------------------|
| Fund | Admin funds agent | `treasury` | `−amt` | `limit += amt` |
| | | `agent:{id}:available` | `+amt` | |
| Reserve | `APPROVED → RESERVED` | `agent:{id}:available` | `−amt` | `reserved += amt` (D-12) |
| | | `agent:{id}:reserved` | `+amt` | |
| Settle | `→ SETTLED` | `agent:{id}:reserved` | `−amt` | `reserved −= amt; spent += amt` |
| | | `agent:{id}:spent` | `+amt` | |
| Release | `→ FAILED` | `agent:{id}:reserved` | `−amt` | `reserved −= amt` |
| | | `agent:{id}:available` | `+amt` | |
| Seller revenue | Gateway settle success | `chain:inbound` | `−amt` | — |
| | | `merchant:{id}:revenue` | `+amt` | |

Each builder (`ReserveEntry(paymentID, agentID, amt)` etc.) is pure and returns an entry that `Balanced()` checks before
insert; a deferred constraint trigger checks again in SQL (D-09). `chain:inbound` is the seller-side counter-account (D-10).

---

## 8. Policy (D-22)

`Evaluate(policy, req, usage) Decision` checks three rules in a fixed order and returns the first deny, else allow:

| # | Rule | Deny reason code |
|---|------|------------------|
| 1 | Agent status is `active` | `agent_paused` |
| 2 | `amount ≤ per_purchase_max` | `per_tx_max` |
| 3 | `usage.today + amount ≤ daily_limit` (UTC day; usage = spent + reserved of today's payments) | `daily_limit` |

An omitted (`null`) limit means "no limit". The orchestrator attaches a `CREATED` payment to the idempotency
claim, then evaluates policy before probing the gateway. Each policy denial records `CREATED → DENIED`
(`policy_deny`) and completes the claim with `422 policy_denied` and the reason code in the same transaction.
An allowed purchase reserves budget before the unpaid probe. A retryable probe failure leaves a
recoverable `RESERVED` payment. The probe validates the seller's quote against the catalog terms (D-24).

The **hard** budget guarantee is D-12, not rule 3: `usage` is read before the reservation, so concurrent requests can
pass rule 3 together. The daily limit is therefore soft (D-22) by up to (in-flight requests × `per_tx_max`).

---

## 9. Outbox → JetStream → consumers (D-25, D-43)

Events (`payment.settled`, `payment.failed`, `payment.denied`, `payment.unknown`) are inserted into `outbox_events` in
the **same tx** as the state change; the row id is the `event_id`. Nothing in the payment path publishes to NATS. The
outbox stays because a NATS publish cannot be atomic with a Postgres commit (D-25).

```mermaid
sequenceDiagram
    autonumber
    participant P as payment tx (api / worker)
    participant DB as Postgres
    participant RL as worker: outbox.Relay
    participant JS as JetStream AGENTPAY_EVENTS
    participant C as worker: durable consumers

    P->>DB: tx: state change + INSERT outbox_events (event_id)
    loop every 1 s
        RL->>DB: tx 1: claim unpublished rows (FOR UPDATE SKIP LOCKED, ORDER BY created_at LIMIT 100), set 30 s lease; COMMIT
        RL->>JS: Publish(EventSubject(type), payload, Nats-Msg-Id = event_id), wait PubAck (2 s), no tx open
        alt PubAck (new or Duplicate)
            RL->>DB: tx 2: UPDATE outbox_events SET published_at = now WHERE claimed by us; COMMIT
        else NATS down / timeout
            RL->>DB: tx 2: clear lease, record last_error (row stays unpublished, retried next tick)
        end
    end
    JS->>C: deliver to reconcile-trigger, stats (each its own durable)
    alt reconcile-trigger (payment.unknown)
        C->>DB: Reconciler.ResolveOne(payment_id) (no-op unless still UNKNOWN)
        C->>JS: Ack
    else stats
        C->>DB: recompute aggregates, write stats cache (Redis, best effort)
        C->>JS: Ack
    end
```

**Relay.** One goroutine in the worker. It claims rows in a short transaction that sets a lease and commits, publishes
**outside any transaction**, then marks the acked rows published in a second short transaction (D-25), so no network
I/O runs while row locks are held. A second relay (rollout overlap) skips locked and leased rows; an expired lease lets
it retry. SQL: [`data-model.md` §4.4](data-model.md). Publishing in `created_at` order gives roughly ordered
delivery, but redelivery can reorder, so **no consumer depends on order**: the payload carries the payment state and a
timestamp, and handlers re-read Postgres when they need current truth.

**Crash between publish and mark-published.** The mark tx never commits, so the row is still unpublished; once the
claim lease expires, the next claim publishes it again with the same `Nats-Msg-Id`. Inside the stream's 2-minute duplicate window JetStream answers
`PubAck{Duplicate: true}` without storing a second copy, and the row is marked. If the relay stays down longer than the
window (NATS or Postgres outage), a second copy can be stored; consumers absorb it because every handler is idempotent
on `event_id`. Either way consumers observe each event's effect once.

**Consumers.** Both are durable pull consumers in the worker with explicit ack, AckWait 30 s and **max 8
deliveries** (D-43). A message that is not acked in time (crash, pod eviction) is redelivered.

| Consumer | Filter | Idempotent on `event_id` because | After 8 deliveries |
|----------|--------|----------------------------------|--------------------|
| `reconcile-trigger` | `agentpay.events.payment.unknown` | `ResolveOne` reads current state; the resolving update is guarded by `WHERE state = 'UNKNOWN'` | `Term` + log; the 10 s polling loop is the backstop (D-18) |
| `stats` | `agentpay.events.>` | Recomputes aggregates from Postgres; a repeat is a no-op. Also feeds the Demo screen's live payment feed (D-43, D-51) | `Term`; the 30 s cache TTL covers it |

There are no webhooks in v1 (D-26 removed): nothing outside the cluster receives events, so there is no delivery
table, backoff schedule or replay.

**Outages.** NATS down: payments are unaffected, rows accumulate (metric `outbox_oldest_unpublished_seconds`), and the
relay drains them in order on recovery with no lost or duplicated effect (D-35). JetStream volume lost: events marked
published but not yet consumed are gone from the stream; an operator resets `published_at` for the affected range and
the relay republishes them (consumers dedupe). Redis down: the `stats` consumer still acks; only the cache write is
skipped.

---

## 10. Invariants

| ID | Invariant | Enforced by | Test |
|----|-----------|-------------|------|
| INV-1 | Postings of every journal entry sum to zero | `Balanced()` in Go + deferred SQL trigger (D-09) | `TestPostingBuildersBalance`, `TestUnbalancedEntryRejectedByTrigger` (planted failure) |
| INV-2 | `budgets.reserved/spent` equal ledger balances of `agent:{id}:reserved/spent`; `limit − reserved − spent` = `available` | Same tx for counters and entry (D-11) | `TestBudgetCountersMatchLedger`, `make audit` |
| INV-3 | `reserved + spent ≤ limit` at all times | Conditional `UPDATE` (D-12) + `CHECK` constraint | `TestConcurrentReservationsNeverOverspend` (1,000 goroutines) |
| INV-4 | At most one settled transfer per payment | One stored nonce (D-16); never re-send from `SUBMITTED`/`UNKNOWN`; unique `(payer, nonce)` | `TestRetryReusesStoredAuthorization`, `TestSettleThenCrashSettlesOnce`, `TestDuplicatePurchaseSettlesOnce` |
| INV-5 | Terminal states never change | `Next` returns `ErrTerminal`; `WHERE state = $cur` guard | `TestNextRejectsTransitionsFromTerminal`, `TestTerminalPaymentRowNeverUpdated` |
| INV-6 | Every `SETTLED` payment has a `payment.settled` outbox event | Inserted in the settle tx, including the reconciler's `chain_used` tx (D-25) | `TestEverySettledPaymentHasOutboxEvent` |
| INV-7 | `UNKNOWN` never releases budget | Release only via `chain_expired_unused`; `abandon` applies only before `SUBMITTED` | `TestUnknownKeepsReservation`, `TestReconcilerNeedsBlockPastValidBefore`, `TestAbandonRejectedFromSubmitted` |
| INV-8 | One payment per `(agent_id, Idempotency-Key)` | Primary key + lease | `TestConcurrentSameKeyCreatesOnePayment` |
| INV-9 | Every outbox event is eventually published, and its effect is observed **exactly once per `event_id`** by each consumer | Outbox in the state tx (D-25); claim lease, publish outside any tx, mark in a second tx; `Nats-Msg-Id = event_id` dedupe window; consumer idempotency on `event_id` (§9) | `TestRelayCrashAfterPublishDeliversOnce`, `TestRelayRepublishOutsideDedupeWindowDeliversOnce`, `TestOutboxDrainsAfterNATSOutage`, `TestConsumerRedeliveryIsIdempotent` |
| INV-10 | Redis and NATS are never on the money-correctness path: with either stopped, purchases reserve, settle and balance exactly as with both up | No money package imports them (`architecture.md` §4); rate limiter fails open; payment path never publishes (D-42, D-43) | `TestMoneyPathImportsNoRedisOrNATS`, `TestRateLimiterFailsOpen`, `TestPurchasesSucceedWithRedisDown`, `TestPurchasesSucceedWithNATSDown` |

Each invariant test ships with a planted failure (e.g. a builder that drops a posting, a reservation without the `WHERE`
guard, a relay that marks rows published before the publish is acked, a `reconcile-trigger` handler without the
`WHERE state = 'UNKNOWN'` guard) that must make it fail (D-35).

---

## 11. Demo scenarios (D-51)

The demo runner (`internal/demo`, api mode, `DEMO_MODE=true` only) runs each scenario as a pure list of steps
(`Scenario`) against the **real** agent API with a dedicated demo agent, then reads the actual outcome from Postgres and
compares it with the expected one (`Check(expected, actual)`, pure). Every scenario starts with its own reset: the
previous demo agent is paused (its rows stay; the ledger is append-only, D-09) and a fresh `demo-<n>` agent is created
and funded with an ordinary `fund` entry. The demo agent's policy is `per_tx_max` $0.50 and `daily_limit` $5.00, and its
rate-limit burst is raised to 100 (D-51). Results are returned, not stored. Idempotency keys are `demo:<run_id>:<step>`. Every scenario ends with the same
two closing checks: the INV-1/INV-2 audit queries return zero rows for the demo agent, and `reserved + spent ≤ limit`
(INV-3). The API shape is in [`api-design.md` §3.4](api-design.md).

| Scenario | Setup | Steps | Expected outcome | Demonstrates |
|----------|-------|-------|------------------|--------------|
| `research-agent` | Budget $1.00 (`1000000`); demo policy | 1. Buy market data ($0.05). 2. Buy news ($0.02). 3. Buy sentiment ($0.15). 4. Buy the premium report ($0.80) | 1-3 `SETTLED`; 4 `DENIED` `policy_denied` / `per_tx_max` with no reservation; `spent = 220000`, `reserved = 0`, `available = 780000`; three `payment.settled` and one `payment.denied` outbox events | Policy is enforced before any money moves (D-22); ledger and counters agree (INV-1, INV-2); every settle has an event (INV-6) |
| `duplicate-retry` | Budget $1.00 | 1. Send `POST /v1/purchases` for market data **5×** in parallel with the same `Idempotency-Key` and body. 2. After the first finishes, send it once more | Exactly **one** payment row and one settled transfer; every response is the same payment (`200`, later ones with `Idempotent-Replayed: true`) or `409 request_in_progress`; `spent = 50000` | One payment per key (INV-8); at most one transfer per payment (INV-4); D-15, D-16 |
| `concurrent-burst` | Budget $0.20 (`200000`); demo policy (the $5.00 daily limit is far above the budget, so only D-12 decides) | 1. Fire **50** parallel market-data purchases ($0.05), each with its own key | Exactly **4** `SETTLED` and exactly **46** `422 insufficient_budget`; no `429` (burst 100 covers all 50); `spent = 200000`, `reserved = 0`; zero overspend | The D-12 conditional `UPDATE` admits only what fits (INV-3); the test is the budget, not the limiter (D-51) |
| `settlement-timeout` | Budget $1.00; runner scripts `mockfacilitator` (`POST /_scenario`): the next `/settle` performs the transfer, then drops the response | 1. Buy market data. 2. Poll the payment (deadline 60 s) | Step 1 returns `202` with state `UNKNOWN`; while `UNKNOWN`, `reserved = 50000` (not released); then the reconciler (fast path: the `reconcile-trigger` consumer; backstop: the 10 s poll) moves it `UNKNOWN → SETTLED`; `spent = 50000`, one transfer | Unknown outcomes keep the reservation (INV-7, D-17); the reconciler decides from chain evidence (D-18); one settle and one event even after the retry path (INV-4, INV-6) |

In mock mode (and on EKS) the reconciler runs unchanged against `mockfacilitator`'s fake chain view (D-04): a JSON-RPC
subset (`eth_call` for USDC `authorizationState`, `eth_getTransactionReceipt`, `eth_getBlockByNumber`) backed by its
record of settled authorizations. Locally with `FACILITATOR=public`, the same scenario resolves against Base Sepolia.

`make demo` runs all four through `POST /v1/admin/demo/scenarios/{name}` and exits non-zero if any check fails; CI runs
it as the end-to-end smoke test (D-35, D-51). A scenario that fails a check is a bug report, not a flaky test: each one
maps to an invariant above.
