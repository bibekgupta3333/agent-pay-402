# AgentPay API Design

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[system-design.md](system-design.md), [data-model.md](data-model.md), [x402-protocol.md](x402-protocol.md),
[wireframes.md](wireframes.md).

`agentpayd` exposes three HTTP surfaces and one stdio surface. All are plain `net/http` with Go 1.22+ pattern
routing (`mux.HandleFunc("POST /v1/purchases", ...)`, D-29).

| Surface | Listener | Callers | Auth |
|---------|----------|---------|------|
| Agent API `/v1/*` | `:8080` | Agents, Python SDK, MCP server | Agent key (D-20) |
| Admin API `/v1/admin/*` | `:8080` | Dashboard (D-28), `curl` | Admin token (D-20) |
| Seller gateway `/{gateway_path...}` | `:8081` | Any x402 V2 client (incl. our broker) | x402 payment (D-03) |
| MCP server | stdio (`cmd/agentpay-mcp`) | LLM hosts | Agent key in env (D-27) |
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
| Request IDs | Client may send `X-Request-Id` (≤ 64 chars `[A-Za-z0-9-]`); otherwise the server makes one. Echoed in the response header, in every problem body, and in every log line with `trace_id` (D-34). |

### 1.2 Authentication

```http
Authorization: Bearer apk_test_5J3mQ9x2...    # agent key: shown once, stored as SHA-256 (D-20)
Authorization: Bearer <AGENTPAY_ADMIN_TOKEN>   # admin token from config, compared in constant time
```

- Agent keys are `apk_test_` + 32 random bytes (base32). Lookup is by `sha256(key)`; there is no other secret.
- An agent key on `/v1/admin/*` ⇒ `403 forbidden`. The admin token on agent routes ⇒ `403 forbidden` (the admin
  has no wallet; it acts on agents through admin routes).
- A **paused** agent can still authenticate and read (`GET /v1/budget`), but every purchase is denied with
  `policy_denied` / reason `agent_paused` (status is the first policy check, D-22).

### 1.3 Money (D-08)

Money is **always** a JSON string holding a non-negative integer count of atomic USDC units (6 decimals).
There is **no** `amount_usd` helper field: one representation means no rounding disagreements. The dashboard
formats with integer math (wireframes rule 4).

```json
{ "amount": "50000", "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e", "network": "eip155:84532" }
```

`"50000"` = 0.05 USDC. Inputs must match `^[0-9]{1,18}$`; decimals, signs, exponents and JSON numbers are
rejected with `400 invalid_request` (`money.Parse` is a pure function, D-30).

### 1.4 Idempotency (D-15)

| Endpoint | `Idempotency-Key` |
|----------|-------------------|
| `POST /v1/purchases` | **Required** (missing ⇒ `400 idempotency_key_required`) |
| `POST /v1/admin/agents/{id}/fund` | **Required** (money moves) |
| Everything else | Ignored |

- Key: 1–128 printable ASCII chars, scoped per agent. Stored with `sha256(method + path + canonical body)`.
- Same key + same body, first request finished ⇒ the stored status and body are replayed, plus
  `Idempotent-Replayed: true`.
- Same key + same body, first request still holding its 60 s lease ⇒ `409 request_in_progress` with
  `Retry-After`. After the lease expires a retry **resumes** the stored payment (system-design.md §4).
- Same key + different body ⇒ `409 idempotency_conflict`.
- A retry of an `UNKNOWN` (or approval-pending) payment gets `202` with its current state, never a new payment
  (D-17). Keys expire after 7 days.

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
- Caches: `GET /v1/services` (and `/{id}`) 60 s TTL, invalidated on any catalog write; `/v1/admin/stats/*` 30 s TTL.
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
| `unauthenticated` | 401 | Missing, unknown or revoked key/token |
| `forbidden` | 403 | Agent key on admin route or vice versa |
| `not_found` | 404 | Unknown ID, or an ID that belongs to another agent (no existence leak) |
| `method_not_allowed` | 405 | Wrong method on a known path (stdlib mux behaviour) |
| `idempotency_conflict` | 409 | Same key, different request |
| `request_in_progress` | 409 | Same key, first request still holds the lease; `Retry-After` set |
| `invalid_state` | 409 | Illegal transition, e.g. approving a settled payment (D-13) |
| `version_conflict` | 409 | `If-Match` version mismatch on PATCH/PUT |
| `payload_too_large` | 413 | Body over 1 MiB |
| `rate_limited` | 429 | Agent's token bucket is empty (D-42); `Retry-After` + `RateLimit-*` set (§1.5) |
| `insufficient_budget` | 422 | D-12 reservation updated zero rows |
| `policy_denied` | 422 | Policy said deny; `reason` ∈ `agent_paused`, `service_not_allowed`, `merchant_not_allowed`, `network_not_allowed`, `asset_not_allowed`, `per_tx_max`, `daily_limit` (D-22) |
| `price_exceeds_max` | 422 | Seller quote above `max_amount` (default: catalog price) |
| `service_disabled` | 422 | Service exists but is disabled |
| `internal` | 500 | Bug. Details only in logs |
| `upstream_failed` | 502 | Seller's upstream returned non-2xx or was unreachable; nothing settled (D-05); `response` member holds the upstream reply |
| `payment_failed` | 502 | Facilitator rejected verify/settle; payment `FAILED`, reservation released |
| `not_ready` | 503 | Shutting down or DB unavailable |

---

## 2. Agent API

| Method & path | Purpose |
|---------------|---------|
| `GET /v1/services` | Marketplace: active services (D-24). Filters `?merchant_id=` |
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
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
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
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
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
| `202` | `CREATED` (`decision: "needs_approval"`) | `payment` only. Waits for an operator (D-23); poll `GET /v1/purchases/{id}` |
| `202` | `UNKNOWN` | `payment` only. Budget stays reserved (D-17); the reconciler resolves it (D-18) |
| `422` | `DENIED` | problem `insufficient_budget` / `policy_denied` / `price_exceeds_max`, with `payment_id` |
| `502` | `FAILED` | problem `upstream_failed` / `payment_failed`; reservation released |

All of the above are final for the key and replayed on retry. `GET /v1/purchases/{id}` returns the same
envelope; `response` appears once a `202` purchase finishes (stored for 7 days with the idempotency record).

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
| `POST /agents` | Create agent + wallet + budget(0) + default policy | `{name}` ⇒ `201 {agent, wallet_address, api_key}`. Key shown **once** |
| `GET /agents` | List | `?status=&q=` (name prefix); rows include `budget` |
| `GET /agents/{id}` | Detail | Identity, wallet address, `budget`, `policy` |
| `PATCH /agents/{id}` | Pause/resume, rename | `{status: "paused"}`; `If-Match: <version>` optional |
| `POST /agents/{id}/rotate-key` | New key, old one revoked | `201 {api_key}` |
| `POST /agents/{id}/fund` † | Top up: treasury → available, `limit += amount` (D-10) | `{amount}` + `Idempotency-Key` |
| `GET /agents/{id}/policy` · `PUT /agents/{id}/policy` | Read / replace policy JSON (D-22) | Body below; `PUT` bumps `version` |
| `POST /merchants` · `GET /merchants` | Merchants (`name`, `pay_to`) | |
| `POST /services` · `GET /services` · `GET /services/{id}` · `PATCH /services/{id}` | Catalog (D-24) | Admin view includes `upstream_url`, `status`; `PATCH` can disable |
| `GET /payments` | All payments | `?state=&agent_id=&service_id=&from=&to=` (RFC 3339), paginated |
| `GET /payments/{id}` | Detail | payment + `x402` + `events` + `ledger` + `approval` |
| `GET /payments/{id}/events` | State history only | `[{from, to, event, at, note}]` |
| `GET /payments/{id}/ledger` | Ledger postings only | `[{entry_id, kind, account, amount, at}]` (signed amounts) |
| `POST /payments/{id}/approve` † | Approve a `needs_approval` payment (D-23) | Event `operator_approve`; runs the reservation, may end `DENIED insufficient_budget`. Not pending ⇒ `409 invalid_state` |
| `POST /payments/{id}/deny` | Deny it | `{note}` ⇒ event `operator_deny`, `DENIED` reason `operator_denied` |
| `GET /reconciliation` | Worker status, `UNKNOWN` queue, mismatches, recent runs | One call feeds the whole screen |
| `POST /reconciliation/{payment_id}/recheck` † | Query `authorizationState` now | Applies D-18 rules; inconclusive ⇒ unchanged |
| `POST /reconciliation/sweep` | Run one sweep now | `202` |
| `GET /webhooks/endpoints` · `POST /webhooks/endpoints` · `PATCH /webhooks/endpoints/{id}` | Subscribers | `POST` returns `secret` once |
| `POST /webhooks/endpoints/{id}/rotate-secret` | New HMAC secret | `201 {secret}` |
| `GET /webhooks/deliveries` | Delivery log | `?status=&endpoint_id=&event_type=` |
| `POST /webhooks/deliveries/{id}/replay` | Re-send the same event (same event ID, D-26) | Resets attempts |
| `GET /stats/overview` | KPI tiles | `?days=7` (1–90) |
| `GET /stats/volume` | Daily settled volume | `?days=7` ⇒ `[{date, volume, tx_count}]`, UTC days, zero-filled |
| `POST /simulate` | Dry-run policy + budget for a basket | No rows written, no money moves |

### 3.1 Policy body (`PUT /v1/admin/agents/{id}/policy`)

```json
{
  "per_tx_max": "200000",
  "daily_limit": "500000",
  "approval_threshold": "150000",
  "allowed_service_ids": ["0193a0b1-1111-7000-8000-000000000001"],
  "allowed_merchant_ids": [],
  "allowed_networks": ["eip155:84532"],
  "allowed_assets": ["0x036CbD53842c5426634e7929541eC2318f3dCF7e"]
}
```

Omitted or `null` limit ⇒ no limit. Empty allowlist ⇒ allow all. Validated by the same pure package that
evaluates it.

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
  "approval": null, "version": 7,
  "created_at": "2026-11-28T14:02:10.903Z", "updated_at": "2026-11-28T14:02:11.482Z"
}
```

### 3.3 `GET /v1/admin/stats/overview?days=7`

```json
{ "days": 7, "volume": "4210000", "tx_count": 318, "success_rate_bps": 9622,
  "active_agents": 4, "registered_agents": 6, "blocked_count": 11, "unknown_count": 1 }
```

`success_rate_bps` = settled / (settled + failed) in basis points (integer, no floats). `blocked_count` = `DENIED`.

### 3.4 `POST /v1/admin/simulate`

```json
{ "agent_id": "0193a0a0-...", "service_ids": ["0193a0b1-...01", "0193a0b1-...05"], "budget_cap": "1000000" }
```

```json
{
  "decision": "deny", "requested": "850000", "available": "312000",
  "items": [
    { "service_id": "0193a0b1-...01", "price": "50000",  "decision": "allow" },
    { "service_id": "0193a0b1-...05", "price": "800000", "decision": "deny", "reason": "per_tx_max" }
  ]
}
```

Items are evaluated in order against a running total (same pure `policy.Evaluate`, D-22), so later items see
earlier ones' usage. `budget_cap` is optional and only narrows `available`. `decision` is `allow` only if all
items allow; `needs_approval` if any item needs it and none deny.

### 3.5 Wireframe mapping

[wireframes.md](wireframes.md) sketches endpoints without the `/admin` prefix. This document is the contract:

| Wireframe | Here |
|-----------|------|
| `/v1/agents…`, `/v1/payments…`, `/v1/stats/*`, `/v1/webhooks/*` | Same path under `/v1/admin/…` |
| `POST /v1/services` | `POST /v1/admin/services` (agents read `GET /v1/services`) |
| `POST /v1/agents/{id}/pause` · `/resume` | `PATCH /v1/admin/agents/{id}` `{status}` |
| `POST /v1/agents/{id}/budget/top-ups` | `POST /v1/admin/agents/{id}/fund` |
| `?status=` on payments | `?state=` (D-13 term) |
| `?range=7d&bucket=day` | `?days=7` (always daily buckets) |
| `GET /v1/reconciliation/queue`, `/status`, `/mismatches` | `GET /v1/admin/reconciliation` (one response) |
| `POST /v1/reconciliation/{id}/check` | `POST /v1/admin/reconciliation/{id}/recheck` |
| `POST /v1/reconciliation/{id}/resolve` | **Not provided.** Only the reconciler resolves `UNKNOWN` from chain evidence (D-13, D-17); `recheck` applies the result |
| `POST /v1/policy/evaluate` | `POST /v1/admin/simulate` |
| `POST /v1/simulator/runs`, `GET …/{id}` | **Not provided in v1.** Real runs use the Python demo agent against the agent API |
| `*_units` field suffix | Plain names (`amount`, `limit`); every money field is atomic units |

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
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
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

## 5. Webhooks (D-25, D-26)

```http
POST https://consumer.example/hooks
Content-Type: application/json
AgentPay-Event-Id: 0193a0c5-aaaa-7bbb-8ccc-000000000123
AgentPay-Event-Type: payment.settled
AgentPay-Signature: t=1764338531,v1=5f2b0c...e91a
```

```json
{
  "id": "0193a0c5-aaaa-7bbb-8ccc-000000000123",
  "type": "payment.settled",
  "created_at": "2026-11-28T14:02:11.482Z",
  "data": { "payment": { "id": "0193a0c4-...", "agent_id": "0193a0a0-...", "service_id": "0193a0b1-...",
            "state": "SETTLED", "amount": "50000", "tx_hash": "0x8c1d...e4f0" } }
}
```

- `v1 = hex(HMAC-SHA256(secret, t + "." + raw_body))`. Consumers recompute, compare in constant time, and reject
  `|now − t| > 300 s`. Signing is a pure function (D-30).
- Event types: `payment.settled`, `payment.failed`, `payment.denied`, `payment.unknown`. No others in v1.
- At-least-once: any non-2xx or no reply within 10 s is a failure. Retry after `30 s × 2^(attempt−1)`
  (30 s … 64 min), 8 attempts, then `dead`. Consumers dedupe on `id`. Replay re-sends the same `id`.

---

## 6. MCP tools (D-27)

`cmd/agentpay-mcp` reads `AGENTPAY_URL` and `AGENTPAY_API_KEY` from env and maps each tool to one agent-API call.

| Tool | Calls | `inputSchema` |
|------|-------|---------------|
| `list_services` | `GET /v1/services` | `{"type":"object","properties":{"merchant_id":{"type":"string"}},"additionalProperties":false}` |
| `get_budget` | `GET /v1/budget` | `{"type":"object","properties":{},"additionalProperties":false}` |
| `purchase` | `POST /v1/purchases` | below |

```json
{
  "type": "object",
  "required": ["service_id", "idempotency_key"],
  "additionalProperties": false,
  "properties": {
    "service_id":      { "type": "string", "description": "From list_services" },
    "idempotency_key": { "type": "string", "maxLength": 128, "description": "Reuse when retrying the same purchase" },
    "max_amount":      { "type": "string", "pattern": "^[0-9]{1,18}$", "description": "Atomic USDC units" },
    "method":          { "type": "string", "enum": ["GET", "POST"], "default": "GET" },
    "path":            { "type": "string", "default": "/" },
    "query":           { "type": "object", "additionalProperties": { "type": "string" } },
    "body":            { "description": "Any JSON value, sent as the request body" }
  }
}
```

Tool results are the API JSON as text content. Problems become `isError: true` with the `code` first, so the
model can tell `insufficient_budget` from `upstream_failed`.

---

## 7. Health

| Path | Meaning |
|------|---------|
| `GET /livez` | Process is up. Always `200 ok` unless the process is wedged. No DB call. |
| `GET /readyz` | `200` if the DB pings within 1 s and all migrations are applied; else `503` with failed checks. Goes `503` at shutdown start so traffic drains. |
| `GET /metrics` | Prometheus text (D-34): `agentpay_payments_total{state}`, `agentpay_payment_duration_seconds`, `agentpay_reservation_denied_total`, `agentpay_outbox_lag_seconds`, `agentpay_webhook_deliveries_total{status}`, `agentpay_gateway_sales_total{outcome}`, Go runtime metrics. |
