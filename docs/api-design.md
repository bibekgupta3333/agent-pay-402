# AgentPay API Design

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[system-design.md](system-design.md), [data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md),
[wireframes.md](wireframes.md).

`agentpayd` exposes three HTTP surfaces. All are Gin routers (`r.POST("/v1/purchases", h.Create)`, D-29).

| Surface | Listener | Callers | Auth |
|---------|----------|---------|------|
| Agent API `/v1/*` | `:8080` | Agents, Python SDK, the demo runner (D-51) | Agent key (D-20) |
| Admin API `/v1/admin/*` | `:8080` | Dashboard (D-28), `curl` | Admin token (D-20) |
| Seller gateway `/{gateway_path...}` | `:8081` | Any x402 V2 client (incl. our broker) | x402 payment (D-03) |
| Health `/livez` `/readyz` `/metrics` | both ports | Compose, Prometheus | none |

---

## 1. Conventions

### 1.1 Basics

| Topic | Rule |
|-------|------|
| Base path | `/v1`. Breaking changes mean `/v2`; additive fields do not. |
| Content type | `application/json; charset=utf-8` in and out. Errors are `application/problem+json` (D-33). |
| Body limit | 1 MiB request bodies; larger ⇒ `413 payload_too_large`. Unknown JSON fields ⇒ `400 invalid_request`. |
| IDs | UUIDv7 strings (`"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01"`), time-ordered, so cursors sort cheaply. |
| Timestamps | RFC 3339 in UTC with milliseconds: `"2026-11-28T14:02:11.482Z"`. Server clock via `clock.Clock` (D-32). |
| Field names | `snake_case`. Enums are lowercase, except payment states which are uppercase as in D-13. |
| Request IDs | Client may send `X-Request-Id` (≤ 64 chars `[A-Za-z0-9-]`); otherwise the server makes one. Echoed in the response header, in every problem body, and in every log line as `request_id` (D-34). |

### 1.2 Authentication

```http
Authorization: Bearer apk_test_5J3mQ9x2...    # agent key: shown once, stored as SHA-256 (D-20)
Authorization: Bearer <AGENTPAY_ADMIN_TOKEN>   # admin token from config, compared in constant time
```

- Agent keys are `apk_test_` + 32 random bytes (unpadded RFC 4648 base32, 52 uppercase chars). Lookup is by
  `sha256(key)`; there is no other secret.
- Anything but the admin token on `/v1/admin/*`, an agent key included, ⇒ `401 unauthenticated`: admin auth never
  looks up agent keys, so a guessed token costs no database query and a database outage cannot turn it into a `500`.
  The admin token on agent routes ⇒ `403 forbidden` (the admin has no wallet; it acts on agents through admin routes).
- A **paused** agent can still authenticate and read (`GET /v1/budget`), but every purchase is denied with
  `policy_denied` / reason `agent_paused` (status is the first policy check, D-22).

### 1.3 Money (D-08)

Money is **always** a JSON string holding an integer count of atomic USDC units (6 decimals). Request amounts are
non-negative; **ledger postings and deltas are signed** (`"-50000"`), and the same codec reads both.
There is **no** `amount_usd` helper field: one representation means no rounding disagreements. The dashboard
formats with integer math (wireframes rule 4).

```json
{ "amount": "50000", "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e", "network": "eip155:84532" }
```

`"50000"` = 0.05 USDC. The canonical form is `^-?(0|[1-9][0-9]{0,17})$` (no leading zeros, at most 18 digits,
no `-0`); request bodies use `money.ParseUnitsPositive`, so signs, zero where a price or amount is expected,
decimals, exponents and JSON numbers are rejected with `400 invalid_request` (pure functions, D-30).

Addresses (`asset`, `pay_to`, wallet addresses) are **lowercase hex** in every response; that is the canonical form
stored in Postgres. Clients and the broker compare addresses case-insensitively (EIP-55 checksums are not used).

### 1.4 Idempotency (D-15)

| Endpoint | `Idempotency-Key` |
|----------|-------------------|
| `POST /v1/purchases` | **Required** (missing ⇒ `400 idempotency_key_required`) |
| `POST /v1/admin/agents/{id}/fund` | **Required** (money moves) |
| Everything else | Ignored |

- Key: 1–128 printable ASCII chars, scoped per agent. Stored with `sha256(method + path + canonical body)`.
- Same key + same body, settled request ⇒ the stored status and body are replayed, plus
  `Idempotent-Replayed: true`.
- While the original request is processing, its durable row is `PENDING`; a retry gets `409 request_in_progress`
  and `Retry-After: 1`. It never calls the processor.
- When processing returns without proof of settlement, the row moves to `UNKNOWN`; the original response and retries
  get `202` with that payment, plus `Idempotent-Replayed: true` on retries. No retry calls the processor again (D-17).
- A failure before the signed `PAYMENT-SIGNATURE` request is sent proves no payment was submitted; the API removes
  that `PENDING` claim and returns the error so the same key can retry. After the signed request is sent, ambiguous
  results remain `UNKNOWN`; any known payer or transaction hash is stored for reconciliation.
- Same key + different body ⇒ `409 idempotency_conflict`.
- M1 implements the minimal buyer vertical slice: the agent requests a purchase, the gateway returns 402, the
  buyer matches the catalog requirements, signs, retries with `PAYMENT-SIGNATURE`, then receives the upstream
  response and settlement result. The API's durable idempotency record protects that flow. M2 adds lease/resume and
  seven-day key-retention behavior from system-design.md §4.

### 1.5 Rate limits and caching (D-42)

Each agent key has a token bucket in Redis (one Lua script, refilled per second). Only agent routes (`/v1/*` minus
`/v1/admin/*`) are limited; the gateway and admin API are not. Every limited response carries the IETF
`RateLimit-*` headers; a refused request gets `429 rate_limited`:

```http
HTTP/1.1 429 Too Many Requests
Content-Type: application/problem+json
Retry-After: 2
RateLimit-Limit: 20
RateLimit-Remaining: 0
RateLimit-Reset: 2
```

- `RateLimit-Limit` = bucket size, `RateLimit-Remaining` = tokens left, `RateLimit-Reset` = seconds until a token is
  free. Defaults (config): 20 burst, 5 requests/s per agent.
- A `429` is returned **before** idempotency or policy run, so nothing is stored and a retry with the same
  `Idempotency-Key` is safe.
- **Redis down ⇒ fail open:** the request is allowed without `RateLimit-*` headers, logged, and counted in
  `agentpay_ratelimit_failopen_total`. The D-12 budget still caps spend.
- Caches: `GET /v1/services` (and `/{id}`) 60 s TTL only, no invalidation: the catalog changes only by migration
  (D-24, D-42). `/v1/admin/stats/*` 30 s TTL.
  Redis down ⇒ read Postgres directly. Budgets, idempotency and payments are never cached.

### 1.6 Pagination

List endpoints take `?limit=` (default 50, max 200) and `?cursor=` and return newest first:

```json
{ "data": [ ... ], "next_cursor": "eyJ0IjoiMjAyNi0xMS0yOFQxNDowMjoxMS40ODJaIiwiaWQiOiIwMTkzLi4uIn0" }
```

The cursor is an opaque base64 of `(created_at, id)` of the last row; `next_cursor` is `null` on the last page.
There are no total counts (they cost a full scan); stats endpoints give totals.

### 1.7 Errors (D-33)

```http
HTTP/1.1 422 Unprocessable Entity
Content-Type: application/problem+json
X-Request-Id: 7f3c9a1e-2b44-4d0e-9f51-0c8e2a6b1d77
```

```json
{
  "type": "https://agentpay.dev/problems/insufficient_budget",
  "title": "Insufficient budget",
  "status": 422,
  "code": "insufficient_budget",
  "detail": "Requested 800000, available 312000.",
  "instance": "/v1/purchases",
  "request_id": "7f3c9a1e-2b44-4d0e-9f51-0c8e2a6b1d77",
  "payment_id": "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01"
}
```

Clients switch on `code`, never on `title` or `detail`. Extension members: `request_id` (always), `payment_id`
(when a payment row exists), `reason` (policy denials), `errors` (field list for `invalid_request`).

**Status `402` is reserved for x402.** The `/v1` API never returns 402: a business denial (budget, policy,
price) is `422`, so an x402 client wrapped around our API can never confuse "AgentPay said no" with "pay this
resource". Only the seller gateway (§4) returns 402.

| Code | HTTP | When |
|------|------|------|
| `invalid_request` | 400 | Malformed JSON, unknown field, bad money string, failed validation (`errors[]`) |
| `idempotency_key_required` | 400 | Missing `Idempotency-Key` where required |
| `unauthenticated` | 401 | Missing, unknown or revoked key/token, or anything but the admin token on an admin route; `WWW-Authenticate: Bearer` set |
| `forbidden` | 403 | Admin token on an agent route |
| `not_found` | 404 | Unknown ID, or an ID that belongs to another agent (no existence leak) |
| `method_not_allowed` | 405 | Wrong method on a known path (stdlib mux behaviour) |
| `idempotency_conflict` | 409 | Same key, different request |
| `request_in_progress` | 409 | Same key, first request's durable state is still `PENDING`; `Retry-After` set |
| `invalid_state` | 409 | Illegal transition, e.g. rechecking a payment that is not `UNKNOWN` (D-13) |
| `version_conflict` | 409 | `If-Match` version mismatch on PATCH/PUT |
| `demo_in_progress` | 409 | Another demo scenario is running (one at a time, D-51) |
| `payload_too_large` | 413 | Body over 1 MiB |
| `rate_limited` | 429 | Agent's token bucket is empty (D-42); `Retry-After` + `RateLimit-*` set (§1.5) |
| `insufficient_budget` | 422 | D-12 reservation updated zero rows |
| `policy_denied` | 422 | Policy said deny; `reason` ∈ `agent_paused`, `per_tx_max`, `daily_limit` (D-22) |
| `price_exceeds_max` | 422 | Seller quote above `max_amount` (default: catalog price) |
| `internal` | 500 | Bug. Details only in logs |
| `upstream_failed` | 502 | Seller's upstream returned non-2xx or was unreachable; nothing settled (D-05); `response` member holds the upstream reply |
| `payment_failed` | 502 | Facilitator rejected verify/settle; payment `FAILED`, reservation released |
| `not_ready` | 503 | Shutting down or DB unavailable |

---

## 2. Agent API

| Method & path | Purpose |
|---------------|---------|
| `GET /v1/services` | The seeded catalog: five demo APIs (D-24), read-only |
| `GET /v1/services/{id}` | One service |
| `POST /v1/purchases` | Buy one call to a service (the broker flow, D-02) |
| `GET /v1/purchases/{id}` | Payment status + stored result (poll after `202`) |
| `GET /v1/purchases` | The calling agent's payments, paginated, `?state=` |
| `GET /v1/budget` | The calling agent's budget and today's usage |

### 2.1 `GET /v1/services`

```json
{
  "data": [{
    "id": "0193a0b1-1111-7000-8000-000000000001",
    "name": "Market data API",
    "description": "Daily OHLCV for a ticker",
    "method": "GET",
    "gateway_url": "http://localhost:8081/paid/market-data",
    "price": "50000",
    "network": "eip155:84532",
    "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
    "pay_to": "0x9a1b3c...77e0",
    "merchant": { "id": "0193a0b0-...", "name": "Demo Data Co" }
  }],
  "next_cursor": null
}
```

`upstream_url` is never shown to agents (admin only).

### 2.2 `POST /v1/purchases`

```http
POST /v1/purchases
Authorization: Bearer apk_test_...
Idempotency-Key: research-run-42-step-3
```

```json
{
  "service_id": "0193a0b1-1111-7000-8000-000000000001",
  "request": { "method": "GET", "path": "/", "query": { "ticker": "ETH" }, "body": null },
  "max_amount": "50000"
}
```

`request.path` is appended to the service's gateway path. `request.body` is any JSON value (sent as
`application/json`) or `null`. `max_amount` is optional; if absent the catalog price is the ceiling.

**Flow** (details in system-design.md): idempotency check → `CREATED` → policy (D-22) → atomic reservation
(D-12) → `APPROVED`, `RESERVED` → nonce stored → `SIGNED` → `SUBMITTED` (persisted before the call, D-14) →
gateway → `SETTLED` | `FAILED` | `UNKNOWN`. `APPROVED` and `RESERVED` commit in **one
transaction**: if D-12 updates zero rows it rolls back and a new transaction records `CREATED → DENIED` (event
`insufficient_budget`), because D-13 has no edge out of `APPROVED` for a failed reservation.

**200 — settled**:

```json
{
  "payment": {
    "id": "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01",
    "state": "SETTLED",
    "service_id": "0193a0b1-1111-7000-8000-000000000001",
    "amount": "50000",
    "network": "eip155:84532",
    "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
    "pay_to": "0x9a1b3c...77e0",
    "payer": "0x4f0e21...c9a2",
    "tx_hash": "0x8c1d...e4f0",
    "created_at": "2026-11-28T14:02:10.903Z",
    "settled_at": "2026-11-28T14:02:11.482Z"
  },
  "budget": { "available": "312000" },
  "response": {
    "status": 200,
    "headers": { "content-type": "application/json" },
    "body": { "ticker": "ETH", "close": "3412.18" }
  }
}
```

`response` is the upstream passthrough. Only `content-type` is copied (no cookies, no hop-by-hop headers).
If the content type is JSON and parses, it is in `body`; otherwise it is base64 in `body_base64`. Bodies over
1 MiB are cut and `truncated: true` is set. The gateway settles only on an upstream `2xx` (D-05), so a `200`
here always carries an upstream `2xx`; any other upstream status ends as `502 upstream_failed` with the upstream
reply in the problem's `response` member.

**Other outcomes**

| HTTP | `payment.state` | Body |
|------|-----------------|------|
| `409` | `PENDING` (not returned by POST) | problem `request_in_progress`; `Retry-After` is set while the original request is executing. GET returns the current `PENDING` envelope with `202` |
| `202` | `UNKNOWN` | The processor outcome is uncertain; the payment envelope is persisted and replayed without another processor call. Later reconciliation is a separate milestone |
| `422` | `DENIED` | problem `insufficient_budget` / `policy_denied` / `price_exceeds_max`, with `payment_id` |
| `502` | `FAILED` | problem `upstream_failed` / `payment_failed`; reservation released |

Settled results replay for the key. `UNKNOWN` results replay as the same payment with its current state and never
start processing again. `GET /v1/purchases/{id}` returns the current envelope; its response is populated after a
confirmed settlement. The M1 purchase row retains the idempotency claim; M2 defines expiry and reconciliation.

### 2.3 `GET /v1/budget`

```json
{
  "agent_id": "0193a0a0-...",
  "status": "active",
  "limit": "1000000",
  "reserved": "50000",
  "spent": "638000",
  "available": "312000",
  "daily": { "limit": "500000", "used": "138000", "resets_at": "2026-11-29T00:00:00.000Z" }
}
```

`available = limit − reserved − spent` (D-11). `daily` is `null` when the policy has no daily limit.

---

## 3. Admin API (dashboard)

All under `/v1/admin`, admin token required. Rows marked † move money and write ledger entries in one
transaction (D-31).

| Method & path | Purpose | Notes |
|---------------|---------|-------|
| `POST /agents` | Create agent + wallet + budget(0) + default policy | `{name}` ⇒ `201 {agent, wallet_address, api_key}`, `Cache-Control: no-store`. Key shown **once**. Taken name ⇒ `400 invalid_request` (field `name`) |
| `GET /agents` | List | `?status=&q=` (name prefix), paginated (§1.6); rows include `budget` |
| `GET /agents/{id}` | Detail | Identity, wallet address, `budget`, `policy` |
| `PATCH /agents/{id}` | Pause/resume, rename | `{status: "paused"}`; `If-Match: <version>` optional (stale ⇒ `409 version_conflict`) |
| `POST /agents/{id}/rotate-key` | New key, old one revoked | `201 {api_key}` |
| `POST /agents/{id}/fund` † | Top up: treasury → available, `limit += amount` (D-10) | `{amount}` + `Idempotency-Key` |
| `GET /agents/{id}/policy` · `PUT /agents/{id}/policy` | Read / replace policy JSON (D-22) | Body below; `PUT` bumps `version` |
| `GET /services` | Seeded catalog, read-only (D-24) | Admin view adds `gateway_path` and `upstream_url`. No create/patch: the catalog changes only by migration |
| `GET /payments` | All payments | `?state=&agent_id=&service_id=&from=&to=` (RFC 3339), paginated |
| `GET /payments/{id}` | Detail | payment + `x402` + `events` + `ledger` |
| `GET /payments/{id}/events` | State history only | `[{from, to, event, at, note}]` |
| `GET /payments/{id}/ledger` | Ledger postings only | `[{entry_id, kind, account, amount, at}]` (signed amounts) |
| `POST /reconciliation/{payment_id}/recheck` † | Payment detail's **Recheck** button, shown only for `UNKNOWN` | Queries `authorizationState` now and applies the D-18 rules; inconclusive ⇒ unchanged (`200` with current state). Not `UNKNOWN` ⇒ `409 invalid_state`. No manual resolve exists (D-17) |
| `GET /stats/overview` | KPI tiles | `?days=7` (1–90) |
| `GET /stats/volume` | Daily settled volume | `?days=7` ⇒ `[{date, volume, tx_count}]`, UTC days, zero-filled |
| `POST /demo/reset` † | Fresh demo agent + budget (D-51) | `DEMO_MODE` only (else `404`). §3.4 |
| `POST /demo/scenarios/{name}` † | Run one demo scenario, return steps and checks (D-51) | `DEMO_MODE` only. §3.4 |

Built so far (M1): the four agent routes without `budget`/`policy` (their tables arrive in M2/M3, and the create
then also writes `budget(0)` and the default policy in the same transaction) and without rename on `PATCH`.

### 3.1 Policy body (`PUT /v1/admin/agents/{id}/policy`)

```json
{
  "per_tx_max": "200000",
  "daily_limit": "500000"
}
```

Two rules only, plus the agent's `active`/`paused` status (D-22). Omitted or `null` ⇒ no limit. Unknown fields ⇒
`400 invalid_request`. Validated by the same pure package that evaluates it.

### 3.2 `GET /v1/admin/payments/{id}`

```json
{
  "id": "0193a0c4-...", "agent_id": "0193a0a0-...", "service_id": "0193a0b1-...",
  "state": "SETTLED", "decision": "allow", "denial_reason": null, "failure_reason": null,
  "idempotency_key": "research-run-42-step-3", "amount": "50000",
  "x402": {
    "version": 2, "scheme": "exact", "network": "eip155:84532",
    "asset": "0x036C...CF7e", "pay_to": "0x9a1b...77e0", "payer": "0x4f0e...c9a2",
    "nonce": "0x5e2c...a91f", "valid_after": "2026-11-28T14:02:10.000Z",
    "valid_before": "2026-11-28T14:04:10.000Z", "tx_hash": "0x8c1d...e4f0"
  },
  "events": [
    { "from": null, "to": "CREATED", "event": "create", "at": "2026-11-28T14:02:10.903Z" },
    { "from": "CREATED", "to": "APPROVED", "event": "policy_allow", "at": "..." },
    { "from": "APPROVED", "to": "RESERVED", "event": "reserve", "at": "..." },
    { "from": "SUBMITTED", "to": "SETTLED", "event": "settle_ok", "at": "2026-11-28T14:02:11.482Z" }
  ],
  "ledger": [
    { "entry_id": 812, "kind": "reserve", "account": "agent:0193a0a0-...:available", "amount": "-50000" },
    { "entry_id": 812, "kind": "reserve", "account": "agent:0193a0a0-...:reserved",  "amount": "50000" },
    { "entry_id": 813, "kind": "settle",  "account": "agent:0193a0a0-...:reserved",  "amount": "-50000" },
    { "entry_id": 813, "kind": "settle",  "account": "agent:0193a0a0-...:spent",     "amount": "50000" }
  ],
  "version": 7,
  "created_at": "2026-11-28T14:02:10.903Z", "updated_at": "2026-11-28T14:02:11.482Z"
}
```

### 3.3 `GET /v1/admin/stats/overview?days=7`

```json
{ "days": 7, "volume": "4210000", "tx_count": 318, "success_rate_bps": 9622,
  "active_agents": 4, "registered_agents": 6, "blocked_count": 11, "unknown_count": 1 }
```

`success_rate_bps` = settled / (settled + failed) in basis points (integer, no floats). `blocked_count` = `DENIED`.

### 3.4 Demo (D-51)

Registered only when `DEMO_MODE=true` (sandbox config); otherwise both paths return `404 not_found`. One run at a
time: a second call while one runs gets `409 demo_in_progress`. Scenario names: `research-agent`, `duplicate-retry`,
`concurrent-burst`, `settlement-timeout` (steps and expectations: system-design.md §11). Unknown name ⇒ `404
not_found`.

**`POST /v1/admin/demo/reset`** pauses the current demo agent (its rows stay; the ledger is append-only) and creates a
fresh `demo-<n>` agent, funded with a normal `fund` entry for a $1.00 budget; its policy is $0.50 per purchase and
$5.00 daily, and its rate-limit burst is raised to 100 (D-51). No body. The Demo screen calls it from its **Reset** button; each scenario run also
resets with its own budget first.

```json
{
  "agent": { "id": "0193a0d1-0000-7000-8000-00000000d001", "name": "demo-7", "status": "active" },
  "budget": { "limit": "1000000", "reserved": "0", "spent": "0", "available": "1000000" },
  "policy": { "per_tx_max": "500000", "daily_limit": "5000000" },
  "previous_agent_id": "0193a0c9-0000-7000-8000-00000000c901"
}
```

**`POST /v1/admin/demo/scenarios/{name}`** runs the scenario synchronously (the longest, `settlement-timeout`, waits up
to 60 s for the reconciler) and returns `200` whether or not the checks passed; `passed` says which. Nothing is
stored beyond the ordinary payments, ledger rows and outbox events the run creates (data-model.md §2.8).

```json
{
  "run_id": "0193a0d2-5c1e-7a00-8000-000000000042",
  "scenario": "concurrent-burst",
  "agent_id": "0193a0d1-0000-7000-8000-00000000d002",
  "started_at": "2026-11-29T10:15:02.114Z",
  "finished_at": "2026-11-29T10:15:03.870Z",
  "passed": true,
  "steps": [
    { "n": 1, "action": "reset", "detail": "demo-8: budget 200000, per_tx_max 500000, daily_limit 5000000", "result": "ok" },
    { "n": 2, "action": "purchase_parallel", "detail": "50 × market-data (50000), distinct keys",
      "result": { "settled": 4, "insufficient_budget": 46, "other": 0 } }
  ],
  "checks": [
    { "name": "settled_count",       "expected": "4",      "actual": "4",      "passed": true, "invariant": "INV-3" },
    { "name": "spent",               "expected": "200000", "actual": "200000", "passed": true, "invariant": "INV-3" },
    { "name": "insufficient_budget", "expected": "46",     "actual": "46",     "passed": true, "invariant": "INV-3" },
    { "name": "reserved",            "expected": "0",      "actual": "0",      "passed": true, "invariant": "INV-3" },
    { "name": "other_outcomes",      "expected": "0",      "actual": "0",      "passed": true, "invariant": null },
    { "name": "ledger_audit_rows",   "expected": "0",      "actual": "0",      "passed": true, "invariant": "INV-2" },
    { "name": "unbalanced_entries",  "expected": "0",      "actual": "0",      "passed": true, "invariant": "INV-1" }
  ]
}
```

A failed check looks the same with `"passed": false` on the check and on the run, for example a broken reservation
guard in `concurrent-burst`:

```json
{ "name": "settled_count", "expected": "4", "actual": "7", "passed": false, "invariant": "INV-3" }
```

`expected` and `actual` are strings (counts, atomic USDC amounts, or states such as `"UNKNOWN→SETTLED"`) so `Check`
compares them exactly with no floats (D-08). `make demo` calls this endpoint for all four names and exits non-zero if
any run has `"passed": false`. The Demo screen's live payment feed is `GET /v1/admin/payments?agent_id=<demo agent>`
polled every second; the budget bar is `GET /v1/admin/agents/{id}`.

### 3.5 Wireframe mapping

The dashboard has four screens (D-28). [wireframes.md](wireframes.md) sketches endpoints without the `/admin` prefix;
this document is the contract:

| Screen | Endpoints |
|--------|-----------|
| Overview | `GET /v1/admin/stats/overview?days=7`, `GET /v1/admin/stats/volume?days=7`, `GET /v1/admin/payments?limit=10` (recent activity) |
| Agents | `GET/POST /v1/admin/agents`, `GET/PATCH /v1/admin/agents/{id}` (pause/resume via `{status}`), `POST /v1/admin/agents/{id}/rotate-key`, `POST /v1/admin/agents/{id}/fund` (budget top-up; `Idempotency-Key` required), `GET/PUT /v1/admin/agents/{id}/policy` |
| Transactions + Payment detail | `GET /v1/admin/payments` (`?state=` is the D-13 term), `GET /v1/admin/payments/{id}` (state timeline, x402 details, ledger lines), `POST /v1/admin/reconciliation/{id}/recheck` (Recheck button, `UNKNOWN` only), `GET /v1/admin/services` (service names for filters) |
| Demo | `POST /v1/admin/demo/reset`, `POST /v1/admin/demo/scenarios/{name}`, `GET /v1/admin/payments?agent_id=` (live feed), `GET /v1/admin/agents/{id}` (budget bar) |

Wireframe conventions mapped here: `?range=7d&bucket=day` ⇒ `?days=7` (always daily buckets); `*_units` field
suffix ⇒ plain names (`amount`, `limit`), every money field is atomic units. Not provided: webhooks, approvals,
marketplace admin, reconciliation queue, simulator (D-07, D-23, D-24, D-26).

---

## 4. Seller gateway (`:8081`)

`ANY /{gateway_path...}` for every active service. Order is D-05: decode → `verify` → forward → `settle` →
respond. **Exact header and payload shapes are owned by [x402-protocol.md](x402-protocol.md)**; this is a summary.

**No payment** ⇒ `402`:

```http
HTTP/1.1 402 Payment Required
PAYMENT-REQUIRED: eyJ4NDAyVmVyc2lvbiI6Miwi...      (base64 of the JSON below)
Content-Type: application/json
```

```json
{
  "x402Version": 2,
  "error": "PAYMENT-SIGNATURE header is required",
  "resource": { "url": "http://localhost:8081/paid/market-data", "description": "Market data API",
                "mimeType": "application/json" },
  "accepts": [{
    "scheme": "exact",
    "network": "eip155:84532",
    "amount": "50000",
    "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
    "payTo": "0x9a1b3c...77e0",
    "maxTimeoutSeconds": 120,
    "extra": { "name": "USDC", "version": "2" }
  }]
}
```

**Paid** (client resends with `PAYMENT-SIGNATURE`) ⇒ upstream status and body, plus:

```http
HTTP/1.1 200 OK
PAYMENT-RESPONSE: eyJzdWNjZXNzIjp0cnVlLC...
```

```json
{ "success": true, "transaction": "0x8c1d...e4f0", "network": "eip155:84532", "payer": "0x4f0e...c9a2" }
```

| Case | Gateway reply |
|------|---------------|
| Undecodable `PAYMENT-SIGNATURE` | `400` |
| Verify fails (wrong amount/payTo/network, used nonce, bad signature) | `402` with `PAYMENT-REQUIRED` and `error` |
| Upstream non-2xx or timeout | Upstream status (or `502` on timeout), **no settle**, no `PAYMENT-RESPONSE` (D-05) |
| Upstream 2xx, settle fails | `402` with a failure `PAYMENT-RESPONSE` (`success:false`, `errorReason`); upstream body withheld |
| Same `(payer, nonce)` seen before | `402`, refused locally before calling the facilitator (also enforced on-chain, D-16) |

Every outcome is a `gateway_sales` row (data-model.md).

---

## 5. Health

| Path | Meaning |
|------|---------|
| `GET /livez` | Process is up: `200 {"status":"ok"}` unless the process is wedged. No DB call. |
| `GET /readyz` | `200 {"status":"ok"}` when the server is listening and the schema version read from Postgres is at least the latest migration embedded in the binary (D-44), checked per request with a 2 s timeout. Otherwise `503 {"status":"not_ready"}`; the reason (DB error or schema behind) goes to the log only, never the body. From shutdown start it is `503 {"status":"draining"}` so traffic drains (D-49). |
| `GET /metrics` | Prometheus text (D-34), unauthenticated, from one process-wide registry (in `all` mode both ports serve the same series, told apart by `server`). Since M1: `agentpay_http_requests_total{server,route,method,status}` and `agentpay_http_request_duration_seconds{server,route,method}` (`route` is the Gin template such as `/v1/purchases/:id`, `unmatched` for 404s; unusual methods are `OTHER`), plus the Go runtime (`go_*`) and process (`process_*`) collectors. Later milestones add `agentpay_payments_total{state}`, `agentpay_payment_duration_seconds`, `agentpay_reservation_denied_total`, `agentpay_outbox_lag_seconds`, `agentpay_gateway_sales_total{outcome}`. |
