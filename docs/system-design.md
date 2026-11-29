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
    participant I as idempotency
    participant O as payment.Orchestrator
    participant DB as Postgres
    participant S as Signer
    participant G as Seller gateway

    A->>H: POST /v1/purchases {service_id} + Idempotency-Key + Bearer
    H->>I: Begin(agent, key, sha256(body))
    alt completed / conflict / in progress
        I-->>A: replay stored response / 409 idempotency_conflict / 409 request_in_progress
    end
    O->>G: GET resource (unpaid probe)
    G-->>O: 402 PAYMENT-REQUIRED
    O->>O: requirements must equal catalog price, payTo, network, asset (else 409 price_mismatch, D-24)
    O->>DB: tx: INSERT payment CREATED, link idempotency row
    O->>O: policy.Evaluate(policy, req, usage)
    alt deny
        O->>DB: tx: CREATED→DENIED, outbox payment.denied, complete key (403)
    else needs_approval
        O->>DB: record decision; release lease
        O-->>A: 202 {status: CREATED, approval: pending}
    end
    O->>DB: tx: CREATED→APPROVED→RESERVED, UPDATE budgets (D-12), ReserveEntry, store nonce + validBefore
    alt UPDATE affected 0 rows
        O->>DB: rollback; tx: CREATED→DENIED (insufficient_budget)
    end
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

The probe runs **before** the payment row exists, so a mismatch creates no payment (D-24). `APPROVED` and `RESERVED`
commit in **one** transaction; a failed reservation rolls it back and records `CREATED → DENIED` (`insufficient_budget`)
instead (D-13). The nonce, `validAfter` and `validBefore` are stored in that same transaction, before any signing
(D-16, D-19).

### 2.2 Classifying the seller response

| Seller response | Meaning | Outcome |
|-----------------|---------|---------|
| `2xx` + `PAYMENT-RESPONSE` success with `transaction` | Settled | `settle_ok` → `SETTLED` |
| `402` + `PAYMENT-REQUIRED`, no `PAYMENT-RESPONSE` | Verify rejected; settle never called (G-1) | `settle_rejected` → `FAILED` |
| `502 upstream_failed` / `503 facilitator_unavailable`, no `PAYMENT-RESPONSE` | Gateway stopped before settle (D-05, G-1) | `settle_rejected` → `FAILED` |
| `402` + `PAYMENT-RESPONSE` success=false | Settle attempted; the tx may still land (D-17) | `outcome_unknown` → `UNKNOWN` |
| Timeout, connection reset, any other status | Cannot know | `outcome_unknown` → `UNKNOWN` |

`ClassifySellerResponse` is pure and table-tested. When in doubt it returns `UNKNOWN`: a short `validBefore` (D-19) means
the reconciler settles the question within about two minutes, and the reservation is never released on a guess (D-17).

---

## 3. Payment state machine (D-13)

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> APPROVED: policy_allow / operator_approve
    CREATED --> DENIED: policy_deny / operator_deny / insufficient_budget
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
| `CREATED` | `operator_approve` | `APPROVED` | none; commits with `reserve` in one tx | Admin API (D-23) |
| `CREATED` | `policy_deny` | `DENIED` | outbox `payment.denied`; complete key `403 policy_denied` | Orchestrator |
| `CREATED` | `operator_deny` | `DENIED` | outbox `payment.denied`; complete key `403 approval_denied` | Admin API |
| `CREATED` | `insufficient_budget` | `DENIED` | outbox `payment.denied`; complete key `422 insufficient_budget` | Orchestrator / Admin API |
| `APPROVED` | `reserve` | `RESERVED` | `UPDATE budgets` (D-12) + `ReserveEntry`; store nonce, `validAfter`, `validBefore` together (D-19) | Orchestrator / Admin API |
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

`policy_needs_approval` changes no state: the payment stays `CREATED` with `approval = pending` until `operator_approve` /
`operator_deny` (D-13, D-23).
Every write is `UPDATE payments SET state = $next WHERE id = $id AND state = $cur`; zero rows means another actor moved
the payment first, and the caller aborts. Each transition also appends a `payment_events` row for the timeline.

---

## 4. Idempotency (D-15)

Keys are scoped per agent: primary key `(agent_id, key)`. The row stays `in_progress` until the payment is terminal, so
a retry can resume a paused or orphaned payment instead of replaying a stale `202`.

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
  CREATED + approval pending          -> 202 again, release lease
  CREATED + approved/no decision      -> evaluate / continue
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

Known v1 limitation: in rows 7 and 9-10 the agent paid but may not get the upstream body (the payment ends `SETTLED`
without a stored response). There are no refunds (D-07); the timeline shows the tx hash.

---

## 6. Reconciliation (D-18)

### 6.1 Restart sweep (every 30 s, and once at startup)

```text
for p in payments where state in (CREATED, RESERVED, SIGNED, SUBMITTED)
                    and key.locked_until < now and not (state=CREATED and approval='pending'):
  if not TakeLease(p.key): continue
  if p.state == SUBMITTED: transition(p, outcome_unknown)    // never re-send (D-17)
  elif p.state in (RESERVED, SIGNED) and p.validBefore - now < 30s:
      transition(p, abandon)                                 // FAILED + ReleaseEntry (D-13)
  else: orchestrator.Resume(p)                               // stores response for replay

// 30 s = seller timeout (20 s) + margin: too little time left to submit and settle safely.
```

### 6.2 Resolving `UNKNOWN` (every 10 s)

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

The result is stored in `reconciliation_reports` and shown in the console.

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

## 8. Policy and approval (D-22, D-23)

`Evaluate(policy, req, usage) Decision` checks rules in a fixed order and returns the first non-allow result:

| # | Rule | Deny reason code |
|---|------|------------------|
| 1 | Agent status is `active` | `agent_paused` |
| 2 | Merchant/service in allowlist; network and asset in allowlist | `merchant_not_allowed`, `network_not_allowed` |
| 3 | `amount ≤ per_tx_max` | `per_tx_limit_exceeded` |
| 4 | `usage.today + amount ≤ daily_limit` (UTC day; usage = spent + reserved of today's payments) | `daily_limit_exceeded` |
| 5 | `amount ≤ approval_threshold`, else `needs_approval` | `approval_required` |

The **hard** budget guarantee is D-12, not rule 4: `usage` is read before the reservation, so concurrent requests can
pass rule 4 together. The daily limit is therefore soft (D-22) by up to (in-flight requests × `per_tx_max`).

Approval flow: the payment waits in `CREATED` with `approval = pending` and the agent gets `202`. The operator calls
approve or deny in the console. **Approve** runs `operator_approve` + `reserve` in one tx (zero rows ⇒ `409
insufficient_budget` to the operator, payment stays `CREATED`); the sweep (§6.1) or the agent's retry then signs and
submits, and the agent reads the result by retrying the key or `GET /v1/purchases/{id}`. **Deny** writes `DENIED` and
completes the key. There is no timeout or auto-escalation (D-23).

---

## 9. Outbox and webhooks (D-25, D-26)

Events (`payment.settled`, `payment.failed`, `payment.denied`, `payment.unknown`) are inserted in the **same tx** as the
state change. The dispatcher:

```text
every 1s:
  rows := UPDATE outbox SET locked_until = now+30s, attempts = attempts+1
          WHERE id IN (SELECT id FROM outbox WHERE status='pending' AND next_attempt_at <= now
                       ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED)
          RETURNING *
  for r in rows (per subscription):
    POST body with AgentPay-Event-Id: r.id,
         AgentPay-Signature: t=<unix>,v1=hex(HMAC-SHA256(secret, t + "." + body))
    2xx           -> status='delivered'
    else/timeout  -> attempts < 8 ? next_attempt_at = NextAttempt(attempts, now) : status='dead'
```

| Attempt | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 |
|---------|---|---|---|---|---|---|---|---|
| Delay before it | 0 | 10 s | 30 s | 2 min | 10 min | 30 min | 1 h | 3 h |

Delays get ±20 % jitter (jitter is an argument, so `NextAttempt` stays pure). A crash mid-delivery leaves the lease to
expire and the event is sent again: delivery is at-least-once, so consumers dedupe on `AgentPay-Event-Id`. `dead` events
can be replayed from the console, which resets `attempts` and `status`.

---

## 10. Invariants

| ID | Invariant | Enforced by | Test |
|----|-----------|-------------|------|
| INV-1 | Postings of every journal entry sum to zero | `Balanced()` in Go + deferred SQL trigger (D-09) | `TestPostingBuildersBalance`, `TestUnbalancedEntryRejectedByTrigger` (planted failure) |
| INV-2 | `budgets.reserved/spent` equal ledger balances of `agent:{id}:reserved/spent`; `limit − reserved − spent` = `available` | Same tx for counters and entry (D-11) | `TestBudgetCountersMatchLedger`, `make audit` |
| INV-3 | `reserved + spent ≤ limit` at all times | Conditional `UPDATE` (D-12) + `CHECK` constraint | `TestConcurrentReservationsNeverOverspend` (1,000 goroutines) |
| INV-4 | At most one settled transfer per payment | One stored nonce (D-16); never re-send from `SUBMITTED`/`UNKNOWN`; unique `(payer, nonce)` | `TestRetryReusesStoredAuthorization`, `TestSettleThenCrashSettlesOnce`, `TestDuplicatePurchaseSettlesOnce` |
| INV-5 | Terminal states never change | `Next` returns `ErrTerminal`; `WHERE state = $cur` guard | `TestNextRejectsTransitionsFromTerminal`, `TestTerminalPaymentRowNeverUpdated` |
| INV-6 | Every `SETTLED` payment has a `payment.settled` outbox event | Inserted in the settle tx (D-25) | `TestEverySettledPaymentHasOutboxEvent` |
| INV-7 | `UNKNOWN` never releases budget | Release only via `chain_expired_unused`; `abandon` applies only before `SUBMITTED` | `TestUnknownKeepsReservation`, `TestReconcilerNeedsBlockPastValidBefore`, `TestAbandonRejectedFromSubmitted` |
| INV-8 | One payment per `(agent_id, Idempotency-Key)` | Primary key + lease | `TestConcurrentSameKeyCreatesOnePayment` |

Each invariant test ships with a planted failure (e.g. a builder that drops a posting, a reservation without the `WHERE`
guard) that must make it fail (D-35).
