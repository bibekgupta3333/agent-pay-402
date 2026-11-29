# Agent.md

Instructions for AI coding agents (Claude Code, Codex, etc.) working in this repository.

AgentPay is a **learning and portfolio project**: x402 V2 payment infrastructure for autonomous AI agents, on testnet
(USDC, Base Sepolia). It must stay **simple**: one Go monolith, Postgres, a Python agent, a Next.js dashboard, docker
compose. Correctness of money handling matters more than features or speed.

## Current phase

**Planning done, M0 next.** No code yet. Milestones M0–M6 are listed in `docs/design-decisions.md`; tasks in `WBS.md`.

## Source of truth

`docs/design-decisions.md`: binding decisions (`D-xx`) and milestones. Never contradict it silently. To change a
decision, edit its row, log it in `CHANGELOG.md`, and update the docs that cite it.

## Rules

- **Money is `money.Amount` (int64 atomic USDC units).** Never floats, anywhere (D-08).
- **The ledger balances.** Every journal entry sums to zero; never update or delete ledger rows (D-09).
- **Persist before acting.** Commit each payment state transition before the side effect it enables (D-14).
- **Never release a reservation on a guess.** Unknown outcomes stay `UNKNOWN` until the reconciler decides (D-17, D-18).
- **One nonce per payment, reused on every retry** (D-16).
- **Budget reservation is one conditional `UPDATE`** (D-12). Don't add locks or caches around it.
- **Stay inside D-07.** No Redis, queues, Kubernetes, mainnet, or new services without a decision row.
- **Own framework (D-29):** stdlib first; no web frameworks, ORMs, DI containers, UI kits or agent frameworks.
- **70 % OOP / 30 % functional (D-30):** objects for I/O and orchestration, pure functions for money rules. See
  `docs/coding-standards.md`.
- **No `time.Now()` outside `internal/clock`** (D-32).
- Cite decision IDs in code where they explain why (`// D-14: SUBMITTED is durable before the call`).
- Every safety check needs a test that proves it can fail (D-35).

## On every meaningful change

- `CHANGELOG.md`: add an entry under `[Unreleased]`.
- `memory.md`: record non-obvious reasoning, gotchas, and failed approaches (newest first).
- `WBS.md`: tick leaves with the PR number; update the progress table.
- At each milestone exit, re-read the docs against the code (docs drift from the plan, not the code).

## Git

- Author and committer: `bibekgupta3333 <bibekgupta3333@gmail.com>` only. **No `Co-Authored-By` trailers** (D-40).
- Conventional Commits; branch `feat/<topic>`, `fix/<topic>`, `docs/<topic>`.

## Commands (planned, created in M0)

- `make help`: list targets
- `make all`: fmt-check, lint, build, test
- `make test` / `make race` / `make integration` (needs Postgres)
- `make up` / `make down`: docker compose stack (Postgres, agentpayd, demo-merchant, mockfacilitator, web)
- `make migrate`: apply migrations
- `make audit`: run the ledger/budget invariant queries (INV-1..INV-6)
- `make agent-demo`: run the Python research agent against the local stack
