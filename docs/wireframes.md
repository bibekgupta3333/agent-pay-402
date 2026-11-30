# AgentPay — Dashboard Wireframes (low-fi)

## Live sandbox screens

- [Overview](evidence/operator-overview-375px.png)
- [Agents](evidence/operator-agents-375px.png)
- [Transactions](evidence/operator-transactions-375px.png)
- [Payment detail](evidence/operator-payment-detail-375px.png)
- [Demo with all four scenarios passing and a live payment feed](evidence/demo-event-feed-375px.png)


Planning artifact for the Next.js + TypeScript operator console (D-28). Grayscale, structure only, not a visual
design. A clickable version of the same screens is in [`wireframes/index.html`](wireframes/index.html).

**Four screens** (D-28): Overview, Agents (with Agent detail: top-up and pause), Transactions + Payment detail,
and Demo (D-51). Every screen shares one shell: a left nav, a top bar with the **Sandbox · Base Sepolia** badge,
and the content area. All numbers in these wireframes are sample data.

Not in v1 (D-07): human approvals (D-23), webhooks (D-26), marketplace admin (D-24 is a seeded, read-only
catalog), the policy simulator, a reconciliation screen, tracing dashboards. Only the reconciler resolves
`UNKNOWN` payments (D-17, D-18); the UI just shows that it is waiting.

## Navigation map

```mermaid
flowchart LR
  Shell["App shell<br/>(left nav + Sandbox · Base Sepolia badge)"]
  Shell --> Overview
  Shell --> Agents
  Shell --> Transactions
  Shell --> Demo

  Overview -- "row click" --> PayDetail[Payment detail]
  Overview -- "KPI: blocked payments" --> Transactions
  Agents -- "row click" --> AgentDetail[Agent detail]
  AgentDetail -- "Top up budget" --> TopUp[Top-up modal]
  AgentDetail -- "payment row" --> PayDetail
  Transactions -- "row click" --> PayDetail
  PayDetail -- "tx hash" --> Basescan[(sepolia.basescan.org)]
  Demo -- "feed row" --> PayDetail
```

## Design rules

1. **Grayscale wireframe.** No brand color. Hierarchy comes from weight, size and spacing only.
2. **Color only for meaning, in status chips.** One fixed mapping used everywhere:
   - `SETTLED` → green · `CREATED / APPROVED / RESERVED / SIGNED / SUBMITTED` (pending) → amber
   - `DENIED` → gray (with reason) · `UNKNOWN` → purple · `FAILED` → red
   - Demo checks reuse it: `PASS` → green, `FAIL` → red, `RUNNING` → amber.
   - Chips always carry text; color is never the only signal.
3. **Money is right-aligned, tabular numerals** (`font-variant-numeric: tabular-nums`). Show USD on top,
   exact USDC underneath at 6 decimals: `$0.05` / `50000` atomic units → rendered `0.050000 USDC`.
4. **Never floats in display logic** (D-08). The API returns integer atomic units (USDC, 6 decimals) as strings;
   the UI formats with integer/BigInt math (`units / 1_000_000`, `units % 1_000_000`). No `parseFloat`.
5. **Sandbox is always visible.** The `Sandbox · Base Sepolia` badge sits in the top bar on every screen.
6. **Hashes and addresses** are monospace, truncated in the middle (`0x3f2a…9c1d`) with a copy button.
7. **Every list has empty, loading and error states**; money-moving actions confirm first.

## Shared shell

```
+-------------------------------------------------------------------------------------------------------+
| AgentPay                                            [ Sandbox · Base Sepolia ]   operator@local  (v)  |
+------------------+------------------------------------------------------------------------------------+
| > Overview       |                                                                                    |
|   Agents         |                         <screen content>                                           |
|   Transactions   |                                                                                    |
|   Demo           |                                                                                    |
+------------------+------------------------------------------------------------------------------------+
```

On phone width the nav becomes a strip above the content; tables scroll inside their own container, never the
page.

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
| Payment volume — last 7 days (USD)                                       [ chart placeholder ]      |
+-----------------------------------------------------------------------------------------------------+
| Recent transactions                                                         [ View all -> ]         |
| Time      Agent                  Service                 Amount (USD)   Status                      |
| 14:02:11  research-agent-01      Market data API               $0.05    [SETTLED]                   |
| 14:01:58  research-agent-01      Premium report               $0.80    [DENIED]  per_tx_max         |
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
`state=DENIED`. Row click opens Payment detail. Auto-refresh every 10 s (polling; no websockets).

---

## 2. Agents (list + Agent detail)

**Purpose.** See every AI agent, whether it is active and how close it is to its budget; top up or pause one.

```
+-----------------------------------------------------------------------------------------------------+
| Agents                                          [ Search name...   ]  [ Status: All v ]             |
+-----------------------------------------------------------------------------------------------------+
| Name                  Status      Budget used / limit                          Last activity        |
| research-agent-01     [ACTIVE]    [#############.......]   $0.72 / $1.00       2 min ago            |
| news-bot              [ACTIVE]    [###.................]   $1.40 / $10.00      5 min ago            |
| analyst-7             [ACTIVE]    [###################.]  $4.75 / $5.00       12 min ago            |
| scraper-legacy        [PAUSED]    [##########..........]   $2.50 / $5.00       3 days ago           |
+-----------------------------------------------------------------------------------------------------+
```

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
| SPENDING POLICY (read-only, D-22)                                                                   |
|  Per-purchase max        $0.50          Daily limit (UTC day)    $1.00                              |
+-----------------------------------------------------------------------------------------------------+
| Recent payments                                                                                     |
| Time      Service                 Amount (USD)   Status       Payment ID                            |
| 14:02:11  Market data API               $0.05    [SETTLED]    pay_01HZY...A1                        |
| 14:01:58  Premium report               $0.80    [DENIED]     pay_01HZY...9F   per_tx_max           |
+-----------------------------------------------------------------------------------------------------+

 Top up budget (modal)
 +---------------------------------------------------+
 | Amount (USD)    [ 1.00 ]      = 1000000 units     |
 | Treasury -> agent:{id}:available, limit += amount |
 |                        [ Cancel ]  [ Top up ]     |
 +---------------------------------------------------+
```

**Data.**
- `GET /v1/admin/agents?status=&q=&cursor=` → `{ data: [{ id, name, status, budget: { limit, reserved, spent,
  available }, last_activity_at }], next_cursor }`
- `GET /v1/admin/agents/{id}` → identity, wallet address, `budget: { limit, reserved, spent, available }`,
  `policy: { per_tx_max, daily_limit }` (all money fields are atomic-unit strings)
- `GET /v1/admin/payments?agent_id={id}&limit=20`
- `POST /v1/admin/agents/{id}/fund` `{ amount }` + **required** `Idempotency-Key` header (treasury → available,
  `limit += amount`; writes ledger entries, D-10, D-11)
- `PATCH /v1/admin/agents/{id}` `{ status: "paused" | "active" }` (pause/resume)

**Interactions.** Row click → Agent detail. Budget bar = (spent + reserved) / limit; striped above 90 % (still
grayscale). Top up opens a modal with amount + confirmation; the UI generates **one Idempotency-Key per modal
open**, so a double-click or retry cannot fund twice (D-15). The amount input is parsed to integer units without
floats. Pause toggles to Resume; a paused agent's new purchases are `DENIED (agent_paused)`. Available =
limit − spent − reserved, computed server-side. Agents are created by API or seed; the demo agent by
`POST /v1/admin/demo/reset`.

---

## 3. Transactions + Payment detail

**Purpose.** Search all payments; drill into one to see its state machine, x402 payload and ledger lines.

```
+-----------------------------------------------------------------------------------------------------+
| Transactions                                                                                        |
| [ Status: All v ] [ Agent: All v ] [ Service: All v ] [ From 2026-11-21 ] [ To 2026-11-28 ]         |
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
|                                               |  Idempotency  agt01-mkt-20261128-0007      [cp]     |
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

An `UNKNOWN` payment (outcome not known after `SUBMITTED`, D-17) replaces the header status line with a banner:

```
+-----------------------------------------------------------------------------------------------------+
| < Transactions / pay_01HZX...3C   [UNKNOWN]     $0.15  (0.150000 USDC)              [ Recheck ]     |
| (i) Waiting for reconciler. The $0.15 stays RESERVED until on-chain evidence decides SETTLED or     |
|     FAILED (D-17, D-18). Last check 13:59:30: authorization unused, still valid. No manual resolve. |
+-----------------------------------------------------------------------------------------------------+
|  o CREATED ... o SUBMITTED 13:57:02.480  * UNKNOWN 13:57:22.500  settle timed out                   |
| LEDGER: only entry 905 reserve (available -0.150000 / reserved +0.150000); no settle yet            |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `GET /v1/admin/payments?state=&agent_id=&service_id=&from=&to=&cursor=&limit=50` (`from`/`to` RFC 3339)
- `GET /v1/admin/payments/{id}` → `{ id, agent_id, service_id, state, decision, denial_reason, failure_reason,
  idempotency_key, amount, x402: { version, scheme, network, asset, pay_to, payer, nonce, valid_after,
  valid_before, tx_hash }, events, ledger, version }` (one call feeds the whole detail page)
- `GET /v1/admin/payments/{id}/events` → `[{ from, to, event, at, note }]` (optional, history only)
- `GET /v1/admin/payments/{id}/ledger` → `[{ entry_id, kind, account, amount, at }]` (signed amounts)
- `POST /v1/admin/reconciliation/{payment_id}/recheck` (UNKNOWN only): asks the reconciler to query
  `authorizationState` now and apply the D-18 rules; inconclusive ⇒ unchanged

**Interactions.** Filters sync to the URL query string (shareable). Tx hash opens
`https://sepolia.basescan.org/tx/{hash}` in a new tab (hidden for mock-facilitator payments, which have no real
transaction). Ledger footer sums each `entry_id` (signed amounts) and flags any non-zero sum in red text (it
should never happen, D-09). Denied payments show the policy reason and no tx hash. An `UNKNOWN` payment polls
every 5 s and shows **Waiting for reconciler**; **Recheck** only asks for an earlier check, the operator can
never pick an outcome.

---

## 4. Demo (D-51)

**Purpose.** One screen that proves the engineering live: run each scripted scenario against the real purchase
API with the dedicated demo agent, watch the payments arrive, and see every expected outcome checked.
Sandbox-only: the screen exists only when the server runs with `DEMO_MODE=true`.

```
+-----------------------------------------------------------------------------------------------------+
| Demo   [ Facilitator: mock ]                                   [ Reset demo ]  [ Run all ]          |
| Sandbox only (DEMO_MODE=true). Drives the real purchase API with the demo agent; testnet, no real $.|
+-----------------------------------------------------------------------------------------------------+
| DEMO AGENT BUDGET   demo-3 · policy: per-purchase max $0.50, daily limit $5.00                      |
|  Limit $1.00   Spent $0.22   Reserved $0.00   Available $0.78                                       |
|  [#####...............................]  spent # / reserved =                                       |
+--------------------------------------------------+--------------------------------------------------+
| 1 research-agent                    [PASS]  [Run]| 2 duplicate-retry                   [PASS]  [Run]|
| $1.00 budget: market data, news, sentiment;      | Same Idempotency-Key sent 5x                     |
| premium report must be denied                    |                                                  |
|  Check                    Expected  Actual       |  Check                    Expected  Actual       |
|  settled purchases        3         3     PASS   |  payments created         1         1     PASS   |
|  spent                    $0.22     $0.22 PASS   |  replayed responses       4         4     PASS   |
|  premium report           DENIED    DENIED PASS  |  charges (settle entries) 1         1     PASS   |
|  ledger balanced          yes       yes   PASS   |                                                  |
+--------------------------------------------------+--------------------------------------------------+
| 3 concurrent-burst                [RUNNING] [Run]| 4 settlement-timeout             [not run] [Run] |
| 50 parallel $0.05 purchases on a $0.20 budget    | Mock facilitator drops the settle response       |
|  settled                  4         -            |  state after timeout      UNKNOWN   -            |
|  insufficient_budget      46        -            |  reserved while UNKNOWN   $0.05     -            |
|  overspend                $0.00     -            |  reconciler resolves to   SETTLED   -            |
|  reserved after           $0.00     -            |  charges                  1         -            |
+--------------------------------------------------+--------------------------------------------------+
| LIVE PAYMENT FEED (demo agent, newest first)                                                        |
| 14:20:03.112  concurrent-burst   Market data   $0.05  [SETTLED]                                     |
| 14:20:03.108  concurrent-burst   Market data   $0.05  [DENIED] insufficient_budget                  |
| 14:19:41.540  duplicate-retry    Market data   $0.05  [SETTLED]  (4 replays, same payment)          |
+-----------------------------------------------------------------------------------------------------+
```

**Data.**
- `POST /v1/admin/demo/reset` → pauses the current demo agent (its rows stay; the ledger is append-only) and creates a
  fresh `demo-<n>` agent funded by a normal `fund` entry; each scenario run also resets with its own budget first
- `POST /v1/admin/demo/scenarios/{name}` with `name` ∈ `research-agent`, `duplicate-retry`, `concurrent-burst`,
  `settlement-timeout` → `{ run_id, scenario, passed, steps, checks: [{ name, expected, actual, passed }] }`, run
  synchronously; exact shape in [api-design.md](api-design.md) §3.4, scripts in [system-design.md](system-design.md) §11
- `GET /v1/admin/payments?agent_id={demo agent}&limit=20&stats_observed=true`, polled every second while the demo agent is displayed
- `GET /v1/admin/agents/{demo agent}` for the budget bar (limit, reserved, spent, available)

**Interactions.** Run disables every Run button until that scenario finishes (one run at a time; the API answers
`409 demo_in_progress` otherwise; Run all runs them in order). In concurrent-burst all 46 refusals are
`DENIED insufficient_budget` payment rows in the feed: the demo agent's rate limit is raised (burst 100, D-51), so
the run tests the budget, not the limiter. Each check turns `PASS`/`FAIL`; a card is `PASS` only if every check passed. Reset demo
confirms first, then clears the cards. During settlement-timeout the feed shows the payment as `UNKNOWN` and the
budget bar keeps it as reserved until the reconciler settles it; clicking a feed row opens Payment detail. The
badge reads **Facilitator: mock** (kind, EKS and the default compose run) or **Facilitator: Base Sepolia
(public)** when a local run sets `FACILITATOR=public`; real testnet is local only (D-51). `make demo` runs the same
four scenarios from the CLI and exits non-zero on any failed check.

---

## Endpoint index (contract: [api-design.md](api-design.md) §3)

All dashboard calls go to `/v1/admin/...` with the admin token.

| Area | Endpoints |
|---|---|
| Stats | `GET /v1/admin/stats/overview?days=7`, `GET /v1/admin/stats/volume?days=7` |
| Agents | `GET /v1/admin/agents`, `GET/PATCH /v1/admin/agents/{id}` (pause/resume via `{status}`), `POST /v1/admin/agents/{id}/fund` (Idempotency-Key required) |
| Payments | `GET /v1/admin/payments` (`state, agent_id, service_id, from, to, cursor`), `GET /v1/admin/payments/{id}`, `GET .../{id}/events`, `GET .../{id}/ledger`, `POST /v1/admin/reconciliation/{payment_id}/recheck` (UNKNOWN only, no manual resolve) |
| Demo | `POST /v1/admin/demo/reset`, `POST /v1/admin/demo/scenarios/{name}` (only with `DEMO_MODE=true`, D-51) |

Conventions: money fields use plain names (`amount`, `limit`, `price`, `volume`) and are atomic USDC units
as strings (`"50000"`); list endpoints return `{ data, next_cursor }`; `Idempotency-Key` is required on
`POST /v1/admin/agents/{id}/fund` (and on the agent's `POST /v1/purchases`).
