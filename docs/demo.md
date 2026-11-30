# AgentPay Demo Walkthrough

Script for a portfolio video or a live demo. Builds on [design-decisions.md](design-decisions.md) (D-51 is the demo
runner), [system-design.md](system-design.md) §11 (scenario scripts) and [deployment.md](deployment.md) (EKS).
Everything runs on testnet: no real money moves, ever (D-06).

The story in one line: **an AI agent pays for APIs on its own, and the money stays correct even when the network,
the facilitator or a pod misbehaves.** Every scenario below proves one engineering problem, not a feature.

## 1. Prerequisites

- Docker (compose), Go 1.26, Python 3.12, Node 22, `make` (D-39).
- A `.env` copied from `.env.example` (admin token, master key; never committed, D-48).
- For the real testnet payment (§5): one agent wallet funded with faucet USDC on Base Sepolia. Follow the
  [faucet runbook](testnet-setup.md). No ETH is needed: EIP-3009 transfers are submitted by the facilitator.
- For the Python agent's LLM mode only: `ANTHROPIC_API_KEY` (optional; the scripted mode needs nothing).
- For EKS (§7): AWS credentials, Terraform, `kubectl`, the `argocd` CLI, and `bootstrap/` applied once (D-46).
- Screen layout for recording: browser on the left (dashboard), terminal on the right.

## 2. Local run

```bash
make up            # Postgres, Redis, NATS, agentpayd all, demo-merchant, mockfacilitator, web (D-36)
make demo          # runs the four scenarios from the CLI; exits non-zero on any failed check
open http://localhost:3000/demo
```

**Say:** "This is one Go binary, Postgres, Redis and NATS. The demo runner is sandbox-only (`DEMO_MODE=true`) and
calls the same purchase API the agent uses, so nothing here is faked except the facilitator." Point at the
**Facilitator: mock** badge and the sandbox note. Click **Reset demo**: the old demo agent is paused (the ledger is
append-only) and a fresh `demo-<n>` agent appears, funded by a normal `fund` entry, with a $0.50 per-purchase max
and a $5.00 daily limit.

## 3. The four scenarios (Demo screen)

Run them in order with each card's **Run** button. Keep the live payment feed and the budget bar in view.

### 3.1 research-agent: policy before money

- **Click:** Run on card 1.
- **Say:** "The agent has $1.00 and a $0.50 per-purchase max. It buys market data, news and sentiment, then tries
  the $0.80 premium report."
- **Audience sees:** three `SETTLED` rows, one `DENIED per_tx_max`; spent $0.22, reserved $0.00, available $0.78;
  every check `PASS`.
- **Why it matters:** policy is evaluated by pure functions before any reservation (D-22), so a denied purchase
  never touches the budget. Open one settled row: state timeline, x402 details, and ledger lines that sum to zero
  (D-09).

### 3.2 duplicate-retry: exactly one charge

- **Click:** Run on card 2.
- **Say:** "Networks retry. Here the same request with the same `Idempotency-Key` goes out five times at once."
- **Audience sees:** one payment in the feed, spent $0.05, checks `payments created 1`, `charges 1`.
- **Why it matters:** idempotency is stored in Postgres with a body hash (D-15), and the EIP-3009 nonce is
  generated once per payment and reused (D-16), so even the USDC contract would reject a second transfer.

### 3.3 concurrent-burst: zero overspend under a race

- **Click:** Run on card 3.
- **Say:** "Fifty purchases of $0.05 fire in parallel against a $0.20 budget. A naive read-then-write would let
  several through."
- **Audience sees:** exactly 4 `SETTLED`; the other 46 `DENIED insufficient_budget`, all in the feed;
  spent $0.20, reserved $0.00, overspend $0.00.
- **Why it matters:** the reservation is one conditional `UPDATE` (D-12), no locks, no cache. The demo agent's rate
  limit is raised (burst 100, D-51) so this tests the budget, not the Redis limiter (a load guard only, D-42).

### 3.4 settlement-timeout: unknown is not failed

- **Click:** Run on card 4. It takes up to a minute; narrate while it waits.
- **Say:** "The facilitator performs the transfer but the response is lost. Did we pay or not? We don't know, so we
  don't guess."
- **Audience sees:** the payment turns `UNKNOWN` (purple); the budget bar keeps $0.05 **reserved**; then the
  reconciler moves it to `SETTLED`. Click the row while it is `UNKNOWN`: **Waiting for reconciler**.
- **Why it matters:** every state is committed before its side effect (D-14); an unknown outcome keeps the
  reservation (D-17) and only on-chain evidence (`authorizationState`) resolves it (D-18). Events go through the
  outbox to NATS, which triggers the reconciler early (D-25, D-43).

Finish with **Run all** on a fresh reset to show four green cards, then mention that CI runs `make demo` as the
end-to-end smoke test (D-35).

## 4. The Python research agent

```bash
make agent-demo    # research agent against the local stack
```

**Say:** "That was a script. This is a real agent: it decides which paid APIs to call for a research question,
gets a `402`, and pays through AgentPay without ever holding a private key (D-21)." Switch to **Transactions**
and filter by the agent: its payments, each with a ledger that balances. In LLM mode the agent picks the APIs;
in scripted mode it follows a fixed plan (same payments, no API key needed).

## 5. One real Base Sepolia payment (local only)

```bash
make down && FACILITATOR=public make up
make testnet-smoke   # the research agent buys market data ($0.05) with real testnet USDC
```

- Before: fund the agent's wallet (address on **Agents → agent detail**) from the Circle USDC faucet, Base Sepolia.
- The Demo badge now reads **Facilitator: Base Sepolia (public)**.
- Open the payment, click the tx hash: `sepolia.basescan.org` shows a 50000-unit USDC transfer to `payTo`.
- **Why it matters:** the x402 V2 wire format, EIP-712 signing and the USDC domain are real, not mocked (D-03, D-21).
  Real testnet is shown locally only; EKS always uses the mock facilitator (D-51).

## 6. Failure moments to show live

**Redis down: purchases still work.**

```bash
docker compose stop redis
make demo            # or Run on research-agent
docker compose start redis
```

All checks pass. **Say:** "Redis is a cache and a rate limiter, never the money path. It fails open; Postgres still
caps the spend" (D-42).

**Worker killed: the reconciler resumes.** On kind or EKS, start settlement-timeout, then while the payment is
`UNKNOWN`:

```bash
kubectl -n agentpay delete pod -l app.kubernetes.io/component=worker
```

The Deployment recreates the worker (`Recreate`, advisory lock, D-49); the new reconciler picks up the `UNKNOWN`
payment from Postgres and settles it. The reservation never moved. **Say:** "State lives in Postgres, so a crash
costs time, never money."

## 7. EKS with Argo CD

```bash
make eks-up          # ~15-20 min: Terraform builds the cluster, installs Argo CD and the root app
make argocd-ui       # https://localhost:8443
```

1. **Release:** show the CI-opened version-bump PR in `infra/gitops/eks/` and merge it. **Say:** "Nobody runs
   `helm install`. Merging is the deploy" (D-50).
2. **Watch the sync** in the Argo CD UI: wave 0 `agentpay-platform`, PreSync migrate Job, wave 1 `agentpay`,
   PostSync smoke Job, all Healthy.
3. **Self-heal (optional):** `kubectl -n agentpay scale deploy agentpay-api --replicas=0`; Argo CD puts it back.
4. **Run the demo:** `kubectl -n agentpay port-forward svc/agentpay-web 3000:3000` and
   `kubectl -n agentpay port-forward svc/agentpay-api 8080:8080`, then Reset demo and Run all (mock facilitator,
   `DEMO_MODE=true` in `values-eks.yaml`). Optionally the worker-kill moment from §6.
5. **Tear down:** `make eks-down` the same day. **Say:** "One Spot node, about 12 cents an hour, and it's gone
   when the demo ends" (D-46).

## 8. Running order

### 3-minute version (video)

| Time | Step |
|------|------|
| 0:00-0:20 | One-line story; Demo screen with the mock badge and the budget bar |
| 0:20-0:50 | research-agent: policy denies the $0.80 report; open one payment's ledger |
| 0:50-1:20 | concurrent-burst: 50 requests, exactly 4 settle, zero overspend |
| 1:20-2:00 | settlement-timeout: `UNKNOWN`, reservation held, reconciler settles it |
| 2:00-2:30 | Basescan tab with a real Base Sepolia tx from a local `FACILITATOR=public` run (pre-recorded) |
| 2:30-3:00 | Argo CD UI with both apps Healthy on EKS; "merge = deploy, `make eks-down` after" |

### 10-minute version (live)

| Time | Step |
|------|------|
| 0:00-1:00 | Problem and architecture: one binary, Postgres for money, Redis and NATS off the money path |
| 1:00-2:00 | `make up`, `make demo` in the terminal; open the Demo screen, Reset demo |
| 2:00-5:00 | The four scenarios (§3), opening one Payment detail and its ledger |
| 5:00-6:00 | `make agent-demo`: the Python agent buys data for a research question |
| 6:00-7:00 | Real Base Sepolia payment and its basescan link (§5) |
| 7:00-8:00 | Failure moments: Redis stopped, demo still green; worker pod deleted, reconciler resumes |
| 8:00-9:30 | EKS: merged bump PR, Argo CD sync waves, Demo Run all on the cluster |
| 9:30-10:00 | `make eks-down`, recap, questions |

Before a live demo, rehearse once end to end and keep a recorded fallback of §5 and §7: faucet limits, public RPC
rate limits and a cold `make eks-up` are the usual surprises.
