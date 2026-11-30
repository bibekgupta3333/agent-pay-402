# AgentPay API Design

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[system-design.md](system-design.md), [data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md),
[wireframes.md](wireframes.md).

The M1 HTTP contract reflects `feat/gateway` at `e9e46cc`. `agentpayd` uses Gin for the API and gateway
listeners (D-29).

| Surface | Listener | Callers | Auth |
|---------|----------|---------|------|
| Agent API `/v1/*` | `:8080` | Agents, Python SDK, the demo runner (D-51) | Agent key (D-20) |
| Admin API `/v1/admin/*` | `:8080` | Dashboard (D-28), `curl` | Admin token (D-20) |
| Seller gateway `/paid/*path` | `:8081` | Any x402 V2 client (incl. our broker) | x402 payment (D-03) |
| Health `/livez` `/readyz` `/metrics` | both ports | Compose, Prometheus | none |

---

## 1. Conventions

### 1.1 Basics

| Topic | Rule |
|-------|------|
| Base path | `/v1`. Breaking changes mean `/v2`; additive fields do not. |
| Content type | `application/json; charset=utf-8` for normal API responses. API problems use `application/problem+json` (D-33). |
| Body limit | Agent create, agent patch and purchase handlers cap their request reads at 1 MiB. Unknown top-level JSON fields return `400 invalid_request`. See §4 for gateway limits. |
| IDs | UUIDv7 strings (`"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01"`), time-ordered, so cursors sort cheaply. |
| Timestamps | RFC 3339 UTC. Admin agent timestamps use fixed milliseconds. Purchase timestamps use Go’s `time.Time` JSON encoding with variable fractional precision. |
| Field names | `snake_case`. Enums are lowercase, except payment states which are uppercase as in D-13. |
| Request IDs | The API accepts `X-Request-Id` with 1–128 printable ASCII characters excluding spaces. Otherwise it generates 32 hex characters. It returns the ID in the response header and includes it in problem bodies and request logs (D-34). |

### 1.2 Authentication

```http
Authorization: Bearer apk_test_5J3mQ9x2...    # agent key: shown once, stored as SHA-256 (D-20)
Authorization: Bearer <AGENTPAY_ADMIN_TOKEN>   # admin token from config, compared in constant time
```

- Agent keys are `apk_test_` followed by 32 random bytes encoded as 52 unpadded base32 characters
  (`A–Z` and `2–7`). The API looks up the SHA-256 hash of the full key.
- Anything but the admin token on `/v1/admin/*`, an agent key included, ⇒ `401 unauthenticated`: admin auth never
  looks up agent keys, so a guessed token costs no database query and a database outage cannot turn it into a `500`.
  The admin token on agent routes ⇒ `403 forbidden` (the admin has no wallet; it acts on agents through admin routes).
- A paused agent can still authenticate. Purchase enforcement of the paused status is part of the planned
  policy checks (D-22).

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

Catalog addresses and admin agent wallet addresses are lowercase hex. The purchase processor records
`payer` in EIP-55 checksum form and lowercases the transaction hash. Compare addresses case-insensitively.

### 1.4 Idempotency (D-15)

| Endpoint | `Idempotency-Key` |
|----------|-------------------|
| `POST /v1/purchases` | **Required** (missing ⇒ `400 idempotency_key_required`) |
| `POST /v1/admin/agents/{id}/fund` | **Required** |
| Everything else | Ignored |

- Key: 1–128 printable ASCII chars, scoped per agent. The purchase hash is SHA-256 of the literal `POST/v1/purchases` followed by the canonical request JSON.
- Same key + same body, settled request ⇒ the stored status and body are replayed, plus
  `Idempotent-Replayed: true`.
- A policy denial is recorded before contacting the gateway. A retry with the same key and body replays
  its `422 policy_denied`, payment ID, and reason even after the agent's policy or status changes.
- While the original request holds the processing lease, a retry gets `409 request_in_progress` and
  `Retry-After: 1`. Only a claim with an expired lease is eligible for recovery.
- When processing returns without proof of settlement, the row moves to `UNKNOWN`; the original response and retries
  get `202` with that payment, plus `Idempotent-Replayed: true` on retries. No retry calls the processor again (D-17).
- A failure before payment creation releases the unattached claim. A definite failure before submission after
  reserving funds releases the hold and records `FAILED`. An ambiguous response after signed submission leaves the
  purchase `UNKNOWN` and keeps the hold. The API records the payer and transaction hash when available.
- Same key + different body ⇒ `409 idempotency_conflict`.
- Completed keys retain their responses for seven days. The historic payment identity still prevents a second
  payment with an expired key. M1 purchases retain their existing lookup and replay behavior.

### 1.5 Rate limits and caching (D-42)

Each agent has a token bucket in Redis (one Lua script, refilled per second). It applies to authenticated
`POST /v1/purchases` before idempotency runs. Every limited response carries the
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
  free. Configure `RATE_LIMIT_BURST` (default 20) and `RATE_LIMIT_RATE` (default 5 per second).
- A `429` is returned **before** idempotency or policy run, so nothing is stored and a retry with the same
  `Idempotency-Key` is safe.
- **Redis down ⇒ fail open:** the request is allowed without `RateLimit-*` headers, logged, and counted in
  `agentpay_ratelimit_fail_open_total`. The D-12 budget still caps spend.
- `GET /v1/services` uses a 60-second TTL and falls back to Postgres on cache failure. Purchases, the gateway, and
  the single-service route read the catalog directly. The admin stats cache is planned for M5.

### 1.6 Pagination

The admin agent list takes `?limit=` (default 50, max 200) and `?cursor=` and returns newest first:

```json
{ "data": [ ... ], "next_cursor": "eyJ0IjoiMjAyNi0xMS0yOFQxNDowMjoxMS40ODJaIiwiaWQiOiIwMTkzLi4uIn0" }
```

The cursor is an opaque unpadded Base64url encoding of `(created_at, id)` of the last row; `next_cursor` is `null` on the last page.
The seeded service catalog returns all services in ID order with `next_cursor: null`.

### 1.7 Errors (D-33)

```http
HTTP/1.1 409 Conflict
Content-Type: application/problem+json
X-Request-Id: 7f3c9a1e2b444d0e9f510c8e2a6b1d77
```

```json
{
  "type": "https://agentpay.dev/problems/idempotency_conflict",
  "title": "Idempotency conflict",
  "status": 409,
  "code": "idempotency_conflict",
  "detail": "Idempotency-Key was already used with a different request",
  "instance": "/v1/purchases",
  "request_id": "7f3c9a1e2b444d0e9f510c8e2a6b1d77"
}
```

Clients switch on `code`. Problems include `request_id`. Admin agent validation can include the `errors`
field list. Later payment and policy problems can include `payment_id` and `reason`.

**Status `402` is reserved for the seller gateway (§4).** The M1 purchase price ceiling returns
`422 price_exceeds_max`. The shared problem catalog also defines codes for later milestones, marked below.

| Code | HTTP | When |
|------|------|------|
| `invalid_request` | 400 | Malformed JSON, unknown field, bad money string, failed validation (`errors[]`) |
| `idempotency_key_required` | 400 | Missing `Idempotency-Key` where required |
| `unauthenticated` | 401 | Missing, unknown or revoked key/token, or anything but the admin token on an admin route; `WWW-Authenticate: Bearer` set |
| `forbidden` | 403 | Admin token on an agent route |
| `not_found` | 404 | Unknown ID, or an ID that belongs to another agent (no existence leak) |
| `method_not_allowed` | 405 | Wrong method on a known path. `Allow` lists the supported methods |
| `idempotency_conflict` | 409 | Same key, different request |
| `request_in_progress` | 409 | Same key, first request's durable state is still `PENDING`; `Retry-After` set |
| `invalid_state` (planned API use) | 409 | Illegal transition, e.g. rechecking a payment that is not `UNKNOWN` (D-13) |
| `version_conflict` | 409 | `If-Match` version mismatch on agent PATCH |
| `demo_in_progress` (planned API use) | 409 | Another demo scenario is running (one at a time, D-51) |
| `payload_too_large` | 413 | Body over 1 MiB |
| `rate_limited` (planned API use) | 429 | Agent's token bucket is empty (D-42); `Retry-After` + `RateLimit-*` set (§1.5) |
| `insufficient_budget` | 422 | D-12 reservation updated zero rows |
| `policy_denied` | 422 | Policy said deny; `reason` ∈ `agent_paused`, `per_tx_max`, `daily_limit` (D-22) |
| `price_exceeds_max` | 422 | Catalog price above the requested `max_amount` |
| `internal` | 500 | Internal failure or processor error before payment can proceed. Details stay in logs |
| `upstream_failed` (planned API use) | 502 | Seller's upstream returned non-2xx or was unreachable; nothing settled (D-05); `response` member holds the upstream reply |
| `payment_failed` | 502 | The buyer or internal gateway established that settlement did not start and released the reservation |
| `not_ready` (planned API use) | 503 | Shutting down or DB unavailable |

---

## 2. Agent API

| Method & path | Purpose |
|---------------|---------|
| `GET /v1/services` | The seeded catalog: five demo APIs (D-24), read-only |
| `GET /v1/services/{id}` | One service |
| `POST /v1/purchases` | Buy one call to a service (the broker flow, D-02) |
| `GET /v1/purchases/{id}` | Payment status + stored result (poll after `202`) |
| `GET /v1/purchases` (planned) | The calling agent’s payments, paginated, `?state=` |
| `GET /v1/budget` | The calling agent's budget |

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
    "pay_to": "0x9a1b3c00000000000000000000000000000077e0",
    "merchant": { "id": "0193a0b0-0000-7000-8000-000000000001", "name": "Demo Data Co" }
  }],
  "next_cursor": null
}
```

`GET /v1/services/{id}` returns a single service object. `gateway_url` uses `GATEWAY_PUBLIC_URL` (default
`http://localhost:8081`). The admin catalog adds `gateway_path` and `upstream_url`.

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

Omit `request` to call the catalog method and path with no query or body. If supplied, `request` must be an
object. Explicit `request: null` returns `400 invalid_request`. The method defaults to the catalog method and
must match it. Use `"/"` or omit `path` for the seeded routes, which match their exact catalog path. `query`
maps strings to strings. A non-null JSON `body` is sent as `application/json`. Optional `max_amount` is a
positive atomic-unit string. The broker requires the exact catalog price, and `max_amount` can impose a lower
ceiling.

The broker claims the key, fetches the challenge over `GATEWAY_INTERNAL_URL` and checks it against the catalog.
It creates the payment and reserves the budget atomically with its approvals and postings. The nonce and validity
are persisted before signing. The signed authorization is stored before `SUBMITTED` is committed and the request is
sent. Settlement moves the hold to spent. An ambiguous outcome preserves the hold in `UNKNOWN` (§1.4).

**200 — settled** (illustrative response)

```json
{
  "payment": {
    "id": "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01",
    "state": "SETTLED",
    "service_id": "0193a0b1-1111-7000-8000-000000000001",
    "amount": "50000",
    "network": "eip155:84532",
    "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
    "pay_to": "0x9a1b3c00000000000000000000000000000077e0",
    "payer": "0x4f0e21...c9a2",
    "tx_hash": "0x8c1d...e4f0",
    "created_at": "2026-11-28T14:02:10.903Z",
    "settled_at": "2026-11-28T14:02:11.482Z"
  },
  "response": {
    "status": 200,
    "headers": { "content-type": "application/json" },
    "body": { "ticker": "ETH", "close": "3412.18" }
  }
}
```

`response` holds the upstream `2xx` status and a headers object with `content-type` when present. A valid JSON
body is returned as JSON. Other content is encoded as a JSON string. If the broker cannot read the body or
it exceeds 1 MiB, `body` is omitted and the payment remains `SETTLED` once settlement is confirmed.

| HTTP | When |
|------|------|
| `200` | `SETTLED` purchase envelope, including on replay or GET |
| `202` | `UNKNOWN` purchase envelope, including on replay or GET. GET also returns `202` while processing |
| `409` | `request_in_progress` with `Retry-After: 1` while a claim is active, or `idempotency_conflict` for a changed request |
| `422` | `price_exceeds_max` before creating a purchase, or `insufficient_budget` for a denied reservation |
| `502` | `payment_failed` when the broker knows settlement did not start and releases the budget |
| `500` | `internal` for processor errors eligible for retry under §1.4 or an internal failure |

`GET /v1/purchases/{id}` returns `404 not_found` for an invalid or unknown ID or a purchase owned by
another agent. When settlement details are unavailable, `payer`, `tx_hash` and `settled_at` can be `null`.
`UNKNOWN` replays without starting another payment. The worker recovers expired leases, and chain reconciliation
is tracked in M3.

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

All under `/v1/admin`, admin token required. M1 exposes the four agent routes and the read-only service catalog.
Routes marked “planned” and the contracts in §§3.1–3.5 cover later milestones. Rows marked † move money and
write ledger entries in one transaction in that design (D-31).

| Method & path | Purpose | Notes |
|---------------|---------|-------|
| `POST /agents` | Create agent and wallet | `{name}` ⇒ `201 {agent, wallet_address, api_key}`, `Cache-Control: no-store`. Key shown **once**. Taken name ⇒ `400 invalid_request` (field `name`) |
| `GET /agents` | List | `?status=&q=` (name prefix), paginated (§1.6) |
| `GET /agents/{id}` | Detail | Agent view with wallet address, budget, policy and up to 20 recent payments |
| `PATCH /agents/{id}` | Pause/resume | `{status: "paused"}`; `If-Match: <version>` optional (stale ⇒ `409 version_conflict`) |
| `POST /agents/{id}/rotate-key` (planned) | New key, old one revoked | `201 {api_key}` |
| `POST /agents/{id}/fund` † | Top up: treasury → available, `limit += amount` (D-10) | `{amount}` + `Idempotency-Key` |
| `GET /agents/{id}/policy` · `PUT /agents/{id}/policy` | Read / replace policy JSON (D-22) | Body below; `PUT` bumps the revision reported in `ETag` |
| `GET /services` | Seeded catalog, read-only (D-24) | Admin view adds `gateway_path` and `upstream_url`. No create/patch: the catalog changes only by migration |
| `GET /payments` | All payments | `?state=&agent_id=&service_id=&from=&to=` (RFC 3339), paginated. Demo passes `stats_observed=true` to wait for the stats consumer to observe the current outcome. |
| `GET /payments/{id}` | Detail | payment + `x402` + `events` + `ledger` |
| `GET /payments/{id}/events` | State history only | `[{from, to, event, at, note}]` |
| `GET /payments/{id}/ledger` | Ledger postings only | `[{entry_id, kind, account, amount, at}]` (signed amounts) |
| `POST /reconciliation/{payment_id}/recheck` † (planned) | Payment detail's **Recheck** button, shown only for `UNKNOWN` | Queries `authorizationState` now and applies the D-18 rules; inconclusive ⇒ unchanged (`200` with current state). Not `UNKNOWN` ⇒ `409 invalid_state`. No manual resolve exists (D-17) |
| `GET /stats/overview` | KPI tiles | `?days=7` (1–90) |
| `GET /stats/volume` | Daily settled volume | `?days=7` ⇒ `[{date, volume, tx_count}]`, UTC days, zero-filled |
| `POST /demo/reset` † | Fresh demo agent + budget (D-51) | `DEMO_MODE` only (else `404`). §3.4 |
| `POST /demo/scenarios/{name}` † | Run one demo scenario, return steps and checks (D-51) | `DEMO_MODE` only. §3.4 |

Each agent view includes `id`, `name`, `status`, `version`, `wallet_address`, `created_at` and `updated_at`.
The create response also includes the wallet address at the top level and reveals the key once. `PATCH`
requires `status` of `active` or `paused` and accepts a positive integer version in `If-Match`, optionally quoted.
A changed status increments the version. Reapplying the current status preserves it. New agents start with a zero
budget and neither policy cap set.

### 3.1 Policy body (`PUT /v1/admin/agents/{id}/policy`)

```json
{
  "per_purchase_max": "200000",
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

Registered only when `DEMO_MODE=true` and `FACILITATOR=mock`; otherwise both paths return `404 not_found`. One run at a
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
  "policy": { "per_purchase_max": "500000", "daily_limit": "5000000" },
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

The listener mounts `/paid/*path` and resolves the exact catalog path and method before requesting payment.
It claims the payer and nonce, verifies, forwards, settles, then responds (D-05). Wire fields are defined in
[x402-protocol.md](x402-protocol.md).

An unpaid request returns `402` with `Cache-Control: no-store`, a JSON body of `{}`, and a base64
`PAYMENT-REQUIRED` header. For `GET /paid/market-data?ticker=ETH`, the header decodes to:

```json
{
  "x402Version": 2,
  "error": "PAYMENT-SIGNATURE header is required",
  "resource": {
    "url": "http://localhost:8081/paid/market-data?ticker=ETH",
    "description": "Paid API service",
    "mimeType": "application/json"
  },
  "accepts": [{
    "scheme": "exact",
    "network": "eip155:84532",
    "amount": "50000",
    "asset": "0x036cbd53842c5426634e7929541ec2318f3dcf7e",
    "payTo": "0x9a1b3c00000000000000000000000000000077e0",
    "maxTimeoutSeconds": 120,
    "extra": { "name": "USDC", "version": "2" }
  }]
}
```

The built-in buyer sends `PAYMENT-SIGNATURE` with the exact challenge `resource.url`, including the query string.
The gateway checks the URL when a client supplies this optional field.
On confirmed settlement the gateway sends the upstream `2xx` status, body and `Content-Type` if present,
plus a successful `PAYMENT-RESPONSE` header and `Cache-Control: no-store`.

| Case | Gateway reply |
|------|---------------|
| Unknown catalog path or wrong method | `404 not_found` or `405 method_not_allowed` with `Allow` |
| Malformed or unsupported `PAYMENT-SIGNATURE` | `400 invalid_request` |
| Resource or terms mismatch, verification rejected, or existing payer/nonce claim | `402` with a fresh `PAYMENT-REQUIRED` and the reason in its `error` field. An existing claim uses `payment_already_used` |
| Replay store error or facilitator verification error | `503` with JSON `error` of `payment_replay_check_unavailable` or `facilitator_unavailable` |
| Verified request body exceeds 1 MiB or cannot be read | `413 payload_too_large` |
| Upstream non-2xx, timeout, or unreadable or over-limit response | `502 {"error":"upstream_failed"}`. Settlement is skipped |
| Settlement unsuccessful or uncertain | `402` with a failure `PAYMENT-RESPONSE` and a JSON `error` equal to `errorReason`. The upstream body is withheld |
| Invalid settlement header data | `502` with JSON `error` of `invalid_settlement_response` or `settlement_outcome_unknown`. The upstream body is withheld |

The upstream receives the request query and body, plus `Accept`, `Content-Type` and `X-Request-Id` when present.
The upstream call has a 20 s timeout and a 1 MiB response cap. The gateway stores the lowercase
`(payer, nonce)` claim in Postgres before verification and retains it for every admitted request. The internal
broker can release a budget hold when the response carries the matching `X-AgentPay-Settlement-Skipped` value.
M1 uses `gateway_nonce_claims` for replay protection. The `gateway_sales` ledger is planned.

---

### Payment event payloads

The payment state transaction stores an outbox record. The worker publishes its JSON payload on
`agentpay.events.payment.settled`, `agentpay.events.payment.failed`, `agentpay.events.payment.denied`,
or `agentpay.events.payment.unknown`. The `event_id` is also the JetStream `Nats-Msg-Id`.

| Fields | Meaning |
| --- | --- |
| `event_id`, `payment_id`, `agent_id`, `service_id` | Identifiers for the event and purchase |
| `state`, `occurred_at` | The committed payment outcome and its timestamp |
| `amount`, `network`, `asset` | Exact amount in unit strings, CAIP-2 network, and token address |
| `tx_hash`, `reason` | Settlement transaction or denial/failure reason, when available |

Consumers commit their effects with an event ID deduplication row. The ledger and budget remain in PostgreSQL.
The stream carries event copies for the worker and contains no signing material or upstream payloads.

## 5. Health

| Path | Meaning |
|------|---------|
| `GET /livez` | Returns `200 {"status":"ok"}` without checking dependencies. |
| `GET /readyz` | `200 {"status":"ok"}` when the server is listening and the schema version read from Postgres is at least the latest migration embedded in the binary (D-44), checked per request with a 2 s timeout. Otherwise `503 {"status":"not_ready"}` with plain JSON. The reason (DB error or schema behind) goes to the log only, never the body. From shutdown start it is `503 {"status":"draining"}` so traffic drains (D-49). |
| `GET /metrics` | Prometheus text (D-34), unauthenticated, from one process-wide registry (in `all` mode all three listeners serve the same series, told apart by `server`). Since M1: `agentpay_http_requests_total{server,route,method,status}` and `agentpay_http_request_duration_seconds{server,route,method}` (`route` is the Gin template such as `/v1/purchases/:id`, `unmatched` for 404s; unusual methods are `OTHER`), plus the Go runtime (`go_*`) and process (`process_*`) collectors. Later milestones add `agentpay_payments_total{state}`, `agentpay_payment_duration_seconds`, `agentpay_reservation_denied_total`, `agentpay_outbox_lag_seconds`, `agentpay_gateway_sales_total{outcome}`. |
