# AgentPay

**Payment infrastructure for autonomous AI agents.** An x402 V2 payment gateway and agent payment broker that lets AI
agents discover, buy and consume paid APIs on their own, inside budgets and spending policies, with idempotent payment
processing, a double-entry ledger and settlement reconciliation. Testnet only: USDC on Base Sepolia.

> **Status: M0 skeleton on `main`** (money type, Postgres store and migrations, config, `agentpayd` modes with
> `/livez` and `/readyz`, local Postgres/Redis/NATS via `make up`). Nothing else below is built yet. Targets are test
> targets, not achieved benchmarks.

## Why

APIs assume human customers: sign-ups, cards, subscriptions, API keys. Agents need to pay per request, within a
budget, without a checkout page, without paying twice, and with an audit trail. x402 says *how* to pay over HTTP.
AgentPay decides *whether* an agent may pay, makes sure it pays at most once, and keeps the books.

## How it works

```mermaid
flowchart LR
    A["Python AI agent"] -->|"POST /v1/purchases<br/>Idempotency-Key"| B["agentpayd<br/>buyer broker"]
    B -->|"policy · reserve budget · sign EIP-3009"| B
    B -->|"PAYMENT-SIGNATURE"| G["agentpayd<br/>seller gateway"]
    G -->|"/verify · /settle"| F["Facilitator<br/>(public or mock)"]
    F --> C[("Base Sepolia<br/>USDC")]
    G --> M["Paid API<br/>(demo merchant)"]
    B --> P[("PostgreSQL<br/>ledger · payments · outbox")]
    B -.->|"rate limits · cache"| R[("Redis")]
    P -->|"outbox relay"| N[["NATS JetStream"]]
    N --> W["worker<br/>reconcile · stats"]
    D["Dashboard (Next.js)"] --> B
```

Example: a research agent with a $1.00 budget buys market data ($0.05), news ($0.02) and sentiment ($0.15) — spend
$0.22, remaining $0.78 — and is denied the $0.80 premium report by policy. AgentPay handles authorization, budget
enforcement, verification and accounting; the agent only does research.

## The engineering problems it solves

| Problem | Approach |
|---------|----------|
| Concurrent budget reservations | One conditional `UPDATE` + CHECK constraint; zero overspend under 1,000 concurrent requests (D-12) |
| Duplicate payments | `Idempotency-Key` + one stored EIP-3009 nonce reused on every retry (D-15, D-16) |
| Settlement succeeded, gateway crashed | Persist-before-acting state machine; `UNKNOWN` resolved on chain via `authorizationState` (D-13, D-14, D-18) |
| Accounting | Append-only double-entry ledger; every entry sums to zero (D-09) |
| Agent governance | Pure-function policy: per-purchase max and daily limit (D-22) |
| Reliable events | Transactional outbox → NATS JetStream → idempotent consumers (D-25, D-43) |
| Showing it works | Demo screen + `make demo`: research agent, duplicate retry, concurrent burst, settlement timeout, each with pass/fail checks (D-51) |
| Abuse control | Per-agent Redis token bucket, failing open so money safety never depends on Redis (D-42) |
| Cheap, real deployment | Two Helm charts from an OCI store, delivered by Argo CD (GitOps) onto a 1-node Spot Graviton EKS cluster on AWS, destroyed after demos (D-44..D-50) |

## Tech stack

Go 1.26 (Gin, `pgx`, `go-ethereum` crypto) · Python 3.12 agent · Next.js + TypeScript dashboard (own
components) · PostgreSQL 16 · Redis 7 · NATS JetStream · x402 V2 · USDC on Base Sepolia · Docker Compose · Helm
(platform + app charts, OCI store on GHCR) · Argo CD (GitOps) · Terraform → AWS EKS (1 × t4g.medium Spot) · GitHub Actions.

## Repository layout

```text
apps/backend   Go monolith (cmd/, internal/, migrations/)
apps/agent     Python AI agent
apps/web       Next.js dashboard
infra/         docker compose, Helm charts, Argo CD apps, Terraform
test/          black-box e2e, fault and outage tests
docs/          design docs, wireframes, demo script
```

## Documentation

| Doc | What's in it |
|-----|--------------|
| [docs/investigation.md](docs/investigation.md) | Problem analysis, scope cuts, risks, key insight |
| [docs/design-decisions.md](docs/design-decisions.md) | **Binding** decisions (`D-xx`) and milestones |
| [docs/architecture.md](docs/architecture.md) | Components, dependencies, deployment |
| [docs/system-design.md](docs/system-design.md) | Flows, payment state machine, crash matrix, reconciliation |
| [docs/api-design.md](docs/api-design.md) | REST API, gateway, demo endpoints |
| [docs/data-model.md](docs/data-model.md) | PostgreSQL schema and key queries |
| [docs/x402-protocol.md](docs/x402-protocol.md) | x402 V2 wire format and EIP-3009 notes |
| [docs/deployment.md](docs/deployment.md) | Helm charts, OCI chart store, Argo CD GitOps, kind, minimal AWS EKS, costs |
| [docs/coding-standards.md](docs/coding-standards.md) | 70 % OOP / 30 % functional, own-framework rule |
| [docs/testing.md](docs/testing.md) | Test pyramid, fault injection, invariants |
| [docs/wireframes.md](docs/wireframes.md) | Dashboard wireframes ([clickable](docs/wireframes/index.html)) |
| [docs/demo.md](docs/demo.md) | Demo walkthrough script (3- and 10-minute versions) |
| [docs/implementation-roadmap.md](docs/implementation-roadmap.md) | Milestones, exit criteria, schedule |
| [WBS.md](WBS.md) | Task-level checklist |

## Project targets (to be tested, not yet achieved)

Zero duplicate settlements in retry testing · zero overspend under 1,000 concurrent requests · recovery from gateway
crashes and settlement timeouts · all four demo scenarios passing on EKS via Argo CD.
