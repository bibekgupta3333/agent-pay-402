# AgentPay — Dashboard Wireframes (low-fi)

Planning artifact for the Next.js + TypeScript operator console. Grayscale, structure only, not a visual
design. A clickable version of the same screens is in [`wireframes/index.html`](wireframes/index.html).

Every screen shares one shell: a left nav, a top bar with the **Sandbox · Base Sepolia** badge, and the
content area. All numbers in these wireframes are sample data.

## Navigation map

```mermaid
flowchart LR
  Shell["App shell<br/>(left nav + Sandbox · Base Sepolia badge)"]
  Shell --> Overview
  Shell --> Agents
  Shell --> Marketplace
  Shell --> Transactions
  Shell --> Recon[Reconciliation]
  Shell --> Webhooks
  Shell --> Sim[Agent simulator]

  Overview -- "row click" --> PayDetail[Payment detail]
  Overview -- "KPI: blocked payments" --> Transactions
  Agents -- "row click" --> AgentDetail[Agent detail]
  Agents -- "Register agent" --> RegAgent[Register agent modal]
  AgentDetail -- "payment row" --> PayDetail
  AgentDetail -- "Top up budget" --> TopUp[Top-up modal]
  Marketplace -- "Register service" --> RegSvc[Register service form]
  Transactions -- "row click" --> PayDetail
  PayDetail -- "tx hash" --> Basescan[(sepolia.basescan.org)]
  Recon -- "payment id" --> PayDetail
  Webhooks -- "event payment id" --> PayDetail
  Sim -- "dry run: POST /v1/admin/simulate" --> Sim
```

## Design rules

1. **Grayscale wireframe.** No brand color. Hierarchy comes from weight, size and spacing only.
2. **Color only for meaning, in status chips.** One fixed mapping used everywhere:
   - `SETTLED` → green · `CREATED / APPROVED / RESERVED / SIGNED / SUBMITTED` (pending) → amber
   - `DENIED` → gray (with reason) · `UNKNOWN` → purple · `FAILED` → red
   - Chips always carry text; color is never the only signal.
3. **Money is right-aligned, tabular numerals** (`font-variant-numeric: tabular-nums`). Show USD on top,
   exact USDC underneath at 6 decimals: `$0.05` / `50000 µUSDC` → rendered `0.050000 USDC`.
4. **Never floats in display logic.** The API returns integer atomic units (USDC, 6 decimals) as strings;
   the UI formats with integer/BigInt math (`units / 1_000_000`, `units % 1_000_000`). No `parseFloat`.
5. **Sandbox is always visible.** The `Sandbox · Base Sepolia` badge sits in the top bar on every screen.
6. **Hashes and addresses** are monospace, truncated in the middle (`0x3f2a…9c1d`) with a copy button.
7. **Every list has empty, loading and error states**; destructive or money-moving actions confirm first.

## Shared shell

```
+-------------------------------------------------------------------------------------------------------+
| AgentPay                                            [ Sandbox · Base Sepolia ]   operator@local  (v)  |
+------------------+------------------------------------------------------------------------------------+
| > Overview       |                                                                                    |
|   Agents         |                         <screen content>                                           |
|   Marketplace    |                                                                                    |
|   Transactions   |                                                                                    |
|   Reconciliation |                                                                                    |
|   Webhooks       |                                                                                    |
|   Simulator      |                                                                                    |
+------------------+------------------------------------------------------------------------------------+
```

On phone width the nav collapses to a horizontal scrollable strip above the content; tables scroll inside
their own container, never the page.

---

## 1. Overview

**Purpose.** At-a-glance health of the sandbox: how much money moved, how much succeeded, and what needs
attention (blocked and unknown payments).

```
+-----------------------------------------------------------------------------------------------------+
| Overview                                                          Range: [ Last 7 days v ]          |
+------------------------+------------------------+------------------------+--------------------------+
| TOTAL VOLUME           | TRANSACTIONS           | ACTIVE AGENTS          | BLOCKED PAYMENTS         |
|              $412.37   |                1,284   |                    6   |                    23    |
|   412.370000 USDC      |  97.2% success         |  of 8 registered       |  denied by policy  (>)   |
+------------------------+------------------------+------------------------+--------------------------+
| Payment volume — last 7 days (USD)                                                                  |
|  $80 |                               ____                                                           |
|  $40 |        ____      ____        |    |      ____      ____                                      |
|   $0 |_____|____|____|____|______|____|____|____|____|____|_____                                    |
|         Mon  Tue  Wed  Thu  Fri  Sat  Sun            [ chart placeholder ]                          |
+-----------------------------------------------------------------------------------------------------+
| Recent transactions                                                         [ View all -> ]         |
| Time      Agent                  Service                 Amount (USD)   Status                      |
| 14:02:11  research-agent-01      Market data API               $0.05    [SETTLED]                   |
|                                                         0.050000 USDC                               |
| 14:01:58  research-agent-01      Premium report               $0.80    [DENIED]  over daily limit   |
| 13:59:40  news-bot               News search                   $0.02    [SUBMITTED]                 |
| 13:57:02  analyst-7              AI sentiment                  $0.15    [UNKNOWN]                   |
| 13:55:19  analyst-7              Company fundamentals          $0.10    [FAILED]                    |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/stats/overview?days=7` → `{ days, volume, tx_count, success_rate_bps, active_agents,
  registered_agents, blocked_count, unknown_count }`
- `GET /v1/admin/stats/volume?days=7` → `[{ date, volume, tx_count }]` (UTC days, zero-filled)
- `GET /v1/admin/payments?limit=10` (newest first by default)

**Interactions.** Range selector refetches stats. Blocked-payments tile links to Transactions filtered by
`state=DENIED`. Row click opens Payment detail. Auto-refresh every 10 s (polling; no websockets needed).

---

## 2. Agents

**Purpose.** See every registered AI agent, whether it is active, and how close it is to its budget.

```
+-----------------------------------------------------------------------------------------------------+
| Agents                        [ Search name...   ]  [ Status: All v ]  [+ Register agent ]          |
+-----------------------------------------------------------------------------------------------------+
| Name                  Status      Budget used / limit                          Last activity        |
| research-agent-01     [ACTIVE]    [#############.......]   $0.72 / $1.00       2 min ago            |
| news-bot              [ACTIVE]    [###.................]   $1.40 / $10.00      5 min ago            |
| analyst-7             [ACTIVE]    [###################.]  $4.75 / $5.00       12 min ago            |
| scraper-legacy        [PAUSED]    [##########..........]   $2.50 / $5.00       3 days ago           |
+-----------------------------------------------------------------------------------------------------+
|                                                              < Prev   Page 1 of 1   Next >          |
+-----------------------------------------------------------------------------------------------------+

 Register agent (modal)
 +---------------------------------------------------+
 | Name            [ research-agent-02             ] |
 | Server creates wallet, budget $0, default policy. |
 |                        [ Cancel ]  [ Register ]   |
 +---------------------------------------------------+
 On success: show agent ID, wallet address + API key ONCE with a copy button. Fund it from Agent detail.
```

**Data.**
- `GET /v1/admin/agents?status=&q=&cursor=` → `{ data: [{ id, name, status, budget: { limit, reserved, spent,
  available }, last_activity_at }], next_cursor }`
- `POST /v1/admin/agents` `{ name }` → `201 { agent, wallet_address, api_key }`

**Interactions.** Row click → Agent detail. Budget bar = (spent + reserved) / limit; turns to a striped
pattern above 90% (still grayscale). Register agent opens modal; API key is shown once.

---

## 3. Agent detail

**Purpose.** Everything about one agent: identity, budget breakdown, spending policy, and its payments.

```
+-----------------------------------------------------------------------------------------------------+
| < Agents / research-agent-01   [ACTIVE]                       [ Top up budget ]  [ Pause agent ]    |
+-----------------------------------+-----------------------------------------------------------------+
| IDENTITY                          | BUDGET                                                          |
| Agent ID   agt_01HZX4...K2  [cp]  |  Limit        Spent        Reserved      Available              |
| Wallet     0x3f2a...9c1d    [cp]  |  $1.00        $0.67        $0.05         $0.28                  |
| Network    base-sepolia           |  1.000000     0.670000     0.050000      0.280000 USDC          |
| Created    2026-11-20 09:14       |  [#############=..............]  spent # / reserved =           |
+-----------------------------------+-----------------------------------------------------------------+
| SPENDING POLICY                                                                    [ Edit policy ]  |
|  Per-transaction max     $0.50          Daily limit          $1.00                                  |
|  Approval threshold      $0.25  (payments above need human approval)                                |
|  Merchant allowlist      Market data API, Company fundamentals, News search, AI sentiment           |
+-----------------------------------------------------------------------------------------------------+
| Recent payments                                                                                     |
| Time      Service                 Amount (USD)   Status       Payment ID                            |
| 14:02:11  Market data API               $0.05    [SETTLED]    pay_01HZY...A1                        |
| 14:01:58  Premium report               $0.80    [DENIED]     pay_01HZY...9F   per-tx max exceeded   |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/agents/{id}` → identity, wallet address, `budget: { limit, reserved, spent, available }`,
  `policy: { per_tx_max, daily_limit, approval_threshold, allowed_service_ids, allowed_merchant_ids,
  allowed_networks, allowed_assets }` (all money fields are atomic-unit strings)
- `GET /v1/admin/payments?agent_id={id}&limit=20`
- `POST /v1/admin/agents/{id}/fund` `{ amount }` + **required** `Idempotency-Key` header (treasury → available,
  `limit += amount`; writes ledger entries)
- `GET /v1/admin/agents/{id}/policy` · `PUT /v1/admin/agents/{id}/policy` (bumps `version`)
- `PATCH /v1/admin/agents/{id}` `{ status: "paused" | "active" }` (pause/resume)
- `POST /v1/admin/agents/{id}/rotate-key` → `201 { api_key }`

**Interactions.** Top up opens a modal with amount + confirmation; the UI generates one Idempotency-Key per
modal open so a double-click or retry cannot fund twice. Pause toggles to Resume; paused agents get
`DENIED (agent paused)` on every new payment. Edit policy is an inline form; the allowlist is a
service multi-select (`allowed_service_ids`; empty = allow all).
Available = limit − spent − reserved, computed server-side.

---

## 4. Marketplace

**Purpose.** Registry of paid (x402-protected) APIs that agents may buy from, and their merchants.

```
+-----------------------------------------------------------------------------------------------------+
| Marketplace                                                                 [+ Register service ]   |
+-----------------------------------------------------------------------------------------------------+
| Name                   Endpoint                          Price / call   Network      Merchant payTo |
| Market data API        GET /paid/market-data                  $0.05    base-sepolia   0x9a1b...77e0 |
| Company fundamentals   GET /paid/fundamentals                 $0.10    base-sepolia   0x9a1b...77e0 |
| News search            GET /paid/news                         $0.02    base-sepolia   0x41cc...0b3a |
| AI sentiment           POST /paid/sentiment                   $0.15    base-sepolia   0x41cc...0b3a |
| Premium report         GET /paid/report                       $0.80    base-sepolia   0x7d02...e991 |
+-----------------------------------------------------------------------------------------------------+

 Register service (side panel)
 +----------------------------------------------------------+
 | Name           [ Weather API                           ] |
 | Method + URL   [GET v] [ upstream https://.../weather  ] |
 | Price / call   [ 0.03 ] USD   (30000 units)              |
 | Network        [ base-sepolia v ]  (only option)         |
 | Asset          USDC (0x036C...CF7e, read-only)           |
 | Merchant       [ Demo Data Co v ]  payTo 0x9a1b...77e0   |
 | Description    [                                       ] |
 |                         [ Cancel ]  [ Register service ] |
 +----------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/services` → `[{ id, name, method, gateway_url, upstream_url, price, network, asset, pay_to,
  merchant, status }]` (agents read the public `GET /v1/services`, without `upstream_url`)
- `POST /v1/admin/services` · `PATCH /v1/admin/services/{id}` (edit or disable)
- `GET /v1/admin/merchants` · `POST /v1/admin/merchants` `{ name, pay_to }` (payTo comes from the merchant)

**Interactions.** Validate `pay_to` is a 0x-address and price > 0 client-side; server is source of truth.
Price input is a decimal string converted to integer units without floats.

---

## 5. Transactions + Payment detail

**Purpose.** Search all payments; drill into one to see its state machine, x402 payload, and ledger.

```
+-----------------------------------------------------------------------------------------------------+
| Transactions                                                                                        |
| [ Status: All v ] [ Agent: All v ] [ Service: All v ] [ From 2026-11-21 ] [ To 2026-11-28 ] [Apply] |
+-----------------------------------------------------------------------------------------------------+
| Created           Payment ID       Agent              Service               Amount (USD)  Status    |
| 11-28 14:02:11    pay_01HZY...A1   research-agent-01  Market data API             $0.05  [SETTLED]  |
| 11-28 14:01:58    pay_01HZY...9F   research-agent-01  Premium report             $0.80  [DENIED]    |
| 11-28 13:57:02    pay_01HZX...3C   analyst-7          AI sentiment                $0.15  [UNKNOWN]  |
+-----------------------------------------------------------------------------------------------------+
|                                                                       < Prev   Next >  (cursor)     |
+-----------------------------------------------------------------------------------------------------+
```

```
+-----------------------------------------------------------------------------------------------------+
| < Transactions / pay_01HZY...A1   [SETTLED]     $0.05  (0.050000 USDC)                              |
+-----------------------------------------------+-----------------------------------------------------+
| STATE TIMELINE                                | x402 DETAILS                                        |
|  o CREATED      14:02:11.020                  |  Version      x402 v2                               |
|  o APPROVED     14:02:11.034  policy ok       |  Scheme       exact                                 |
|  o RESERVED     14:02:11.041  hold $0.05      |  Network      eip155:84532 (base-sepolia)           |
|  o SIGNED       14:02:11.210  EIP-3009        |  Amount       50000 units (0.050000 USDC)           |
|  o SUBMITTED    14:02:11.480  facilitator     |  payTo        0x9a1b...77e0                [cp]     |
|  * SETTLED      14:02:13.902  block 1928374   |  Nonce        0x5be1...02af                [cp]     |
|                                               |  Tx hash      0x8c4d...e1f0  [basescan ->]          |
| (UNKNOWN path shows: SUBMITTED -> UNKNOWN ->  |  Idempotency  agt01-mkt-20261128-0007      [cp]     |
|  RECONCILED -> SETTLED/FAILED)                |                                                     |
+-----------------------------------------------+-----------------------------------------------------+
| LEDGER ENTRIES (double-entry, signed amounts)                                                       |
| Entry  Kind      Account                                    Amount (USDC)                           |
| 812    reserve   agent:research-agent-01:available              -0.050000                           |
| 812    reserve   agent:research-agent-01:reserved               +0.050000                           |
| 813    settle    agent:research-agent-01:reserved               -0.050000                           |
| 813    settle    agent:research-agent-01:spent                  +0.050000                           |
|                  Sum of each entry                               0.000000  (balanced)               |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/payments?state=&agent_id=&service_id=&from=&to=&cursor=&limit=50` (`from`/`to` RFC 3339)
- `GET /v1/admin/payments/{id}` → `{ id, agent_id, service_id, state, decision, denial_reason, failure_reason,
  idempotency_key, amount, x402: { version, scheme, network, asset, pay_to, payer, nonce, valid_after,
  valid_before, tx_hash }, events, ledger, approval, version }` (one call feeds the whole detail page)
- `GET /v1/admin/payments/{id}/events` → `[{ from, to, event, at, note }]` (optional, history only)
- `GET /v1/admin/payments/{id}/ledger` → `[{ entry_id, kind, account, amount, at }]` (signed amounts)
- `POST /v1/admin/payments/{id}/approve` · `POST /v1/admin/payments/{id}/deny` `{ note }` (payments awaiting
  approval, `decision: "needs_approval"`)

**Interactions.** Filters sync to the URL query string (shareable). Tx hash opens
`https://sepolia.basescan.org/tx/{hash}` in a new tab. Ledger footer sums each `entry_id` (signed amounts) and
flags any non-zero sum in red text (it should never happen). A payment awaiting approval shows
**Approve** / **Deny** buttons in the header; approve may still end `DENIED insufficient_budget`. Denied payments show the policy reason and no tx hash.

---

## 6. Reconciliation

**Purpose.** Payments whose on-chain outcome is not yet known (`UNKNOWN`), and any ledger vs chain mismatch.

```
+-----------------------------------------------------------------------------------------------------+
| Reconciliation                         Worker: running · next sweep in 00:42     [ Run sweep now ]  |
+-----------------------------------------------------------------------------------------------------+
| UNKNOWN queue (3)                                                                                   |
| Payment ID       Agent        Amount   Submitted  Last checked  authorizationState   Action         |
| pay_01HZX...3C   analyst-7     $0.15   13:57:02   13:59:30      used (true)          -> SETTLED     |
| pay_01HZX...2B   news-bot      $0.02   13:50:44   13:59:30      unused (false)       [ Recheck ]    |
| pay_01HZW...0A   analyst-7     $0.10   13:41:09   13:59:31      rpc error (retry 3)  [ Recheck ]    |
+-----------------------------------------------------------------------------------------------------+
| Only the reconciler resolves UNKNOWN (D-17/D-18). Recheck queries the chain now and applies the     |
| same rules: used -> SETTLED · unused + authorization expired -> FAILED · inconclusive -> unchanged. |
+-----------------------------------------------------------------------------------------------------+
| Mismatches (1)                                                                                      |
| Detected      Payment ID       Ledger says     Chain says      Delta (USDC)    Action               |
| 11-27 22:10   pay_01HZQ...7D   SETTLED         not found       0.100000        [ Investigate ]      |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/reconciliation` → worker status, `UNKNOWN` queue (`last_checked_at`, `authorization_state`,
  attempts, last error), mismatches and recent runs, in one response
- `POST /v1/admin/reconciliation/{payment_id}/recheck` (query `authorizationState(authorizer, nonce)` now and
  apply the D-18 rules; inconclusive ⇒ unchanged)
- `POST /v1/admin/reconciliation/sweep` → `202`

**Interactions.** There is no manual resolve: operators cannot pick an outcome, only ask for a recheck. The
row updates from the recheck response. Payment ID links to Payment detail.

---

## 7. Webhooks

**Purpose.** Manage subscriber endpoints and inspect the outbox delivery log; replay failed deliveries.

```
+-----------------------------------------------------------------------------------------------------+
| Webhooks                                                                      [+ Add endpoint ]     |
+-----------------------------------------------------------------------------------------------------+
| Endpoints                                                                                           |
| URL                                        Events                         Status      Secret        |
| https://localhost:9000/hooks/agentpay      payment.settled, payment.*     [ENABLED]  whsec_...[rot] |
| https://example.test/ops                   payment.unknown               [DISABLED]  whsec_...[rot] |
+-----------------------------------------------------------------------------------------------------+
| Deliveries                                  [ Status: All v ] [ Endpoint: All v ]                   |
| Time      Event             Payment         Endpoint          Status        Attempts   Next retry   |
| 14:02:14  payment.settled   pay_..A1        localhost:9000    [DELIVERED]   1          -            |
| 13:57:05  payment.unknown   pay_..3C        example.test      [RETRYING]    3 / 8      14:05:00     |
| 13:20:11  payment.failed    pay_..5E        localhost:9000    [DEAD]        8 / 8      - [Replay]   |
+-----------------------------------------------------------------------------------------------------+
| Expand row -> request body (JSON), signature header, last response code + body (truncated)          |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/webhooks/endpoints` · `POST /v1/admin/webhooks/endpoints` (returns `secret` once) ·
  `PATCH /v1/admin/webhooks/endpoints/{id}`
- `POST /v1/admin/webhooks/endpoints/{id}/rotate-secret` → `201 { secret }`
- `GET /v1/admin/webhooks/deliveries?status=&endpoint_id=&event_type=&cursor=` →
  `[{ id, event_type, payment_id, endpoint_id, status, attempts, max_attempts, next_attempt_at,
  last_response_code }]`
- `POST /v1/admin/webhooks/deliveries/{id}/replay` (re-sends the same event ID, resets attempts)

**Interactions.** Replay confirms and keeps the original event ID so receivers can dedupe. Delivery status
chips reuse the meaning colors (delivered = green, retrying = amber, dead = red).

---

## 8. Agent simulator — "Financial Research Agent"

**Purpose.** Demo screen: pick paid APIs for a research task under a budget and see the policy decision
before the agent actually pays. Dry run only: nothing is written and no money moves.

```
+-----------------------------------------------------------------------------------------------------+
| Agent simulator — Financial Research Agent                       Agent: [ research-agent-01 v ]     |
+-----------------------------------------------------+-----------------------------------------------+
| Task budget   [ 1.00 ] USD                          | SUMMARY                                       |
|                                                     |  Budget              $1.00                    |
| Paid APIs to call                         Price     |  Requested spend     $1.12                    |
|  [x] Market data                           $0.05    |  Remaining           -$0.12                   |
|  [x] Company fundamentals                  $0.10    |                                               |
|  [x] News search                           $0.02    |  POLICY DECISION                              |
|  [x] AI sentiment                          $0.15    |  [DENIED] requested $1.12 exceeds task        |
|  [x] Premium report                        $0.80    |  budget $1.00; Premium report $0.80 exceeds   |
|                                                     |  per-tx max $0.50                             |
|                                                     |                                               |
|  [ Simulate (dry run) ]                             |  Per-call: market ok · fundamentals ok ·      |
|                                                     |  news ok · report DENIED                      |
+-----------------------------------------------------+-----------------------------------------------+
| Real runs: Python demo agent -> agent API (POST /v1/purchases); payments then show in Transactions  |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/services` (prices) · `GET /v1/admin/agents/{id}` (policy, available budget)
- `POST /v1/admin/simulate` `{ agent_id, service_ids, budget_cap? }` → `{ decision: "allow" | "deny" |
  "needs_approval", requested, available, items: [{ service_id, price, decision, reason? }] }`. Items are
  checked in order against a running total; `budget_cap` only narrows `available`. No rows, no money moves.

**Interactions.** Summary recomputes live on every checkbox change (client math in integer units), then
calls simulate (debounced) for the authoritative decision and per-item reasons (e.g. `per_tx_max`). There
is no "run" endpoint in v1; the screen shows the CLI command for the Python demo agent instead.

---

## Endpoint index (contract: [api-design.md](api-design.md) §3)

All dashboard calls go to `/v1/admin/...` with the admin token.

| Area | Endpoints |
|---|---|
| Stats | `GET /v1/admin/stats/overview?days=7`, `GET /v1/admin/stats/volume?days=7` |
| Agents | `GET/POST /v1/admin/agents`, `GET/PATCH /v1/admin/agents/{id}` (pause/resume via `{status}`), `POST /v1/admin/agents/{id}/rotate-key`, `POST /v1/admin/agents/{id}/fund` (Idempotency-Key required), `GET/PUT /v1/admin/agents/{id}/policy` |
| Services | `GET/POST /v1/admin/services`, `GET/PATCH /v1/admin/services/{id}`, `GET/POST /v1/admin/merchants` |
| Payments | `GET /v1/admin/payments` (`state, agent_id, service_id, from, to, cursor`), `GET /v1/admin/payments/{id}`, `GET .../{id}/events`, `GET .../{id}/ledger` |
| Approvals | `POST /v1/admin/payments/{id}/approve`, `POST /v1/admin/payments/{id}/deny` |
| Reconciliation | `GET /v1/admin/reconciliation`, `POST /v1/admin/reconciliation/{payment_id}/recheck`, `POST /v1/admin/reconciliation/sweep` (no manual resolve) |
| Webhooks | `GET/POST /v1/admin/webhooks/endpoints`, `PATCH .../endpoints/{id}`, `POST .../endpoints/{id}/rotate-secret`, `GET /v1/admin/webhooks/deliveries`, `POST .../deliveries/{id}/replay` |
| Simulator | `POST /v1/admin/simulate` (dry run) |

Conventions: money fields use plain names (`amount`, `limit`, `price`, `volume`) and are atomic USDC units
as strings (`"50000"`); list endpoints return `{ data, next_cursor }`; `Idempotency-Key` is required on
`POST /v1/admin/agents/{id}/fund` (and on the agent's `POST /v1/purchases`).
