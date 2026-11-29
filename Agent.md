# Agent.md

Instructions for AI coding agents (Claude Code, Codex, etc.) working in this repository.

AgentPay is a **learning and portfolio project**: x402 V2 payment infrastructure for autonomous AI agents, on testnet
(USDC, Base Sepolia). It must stay **simple**: one Go monolith (one image, three modes), Postgres, Redis, NATS
JetStream, a Python agent, a Next.js dashboard; docker compose locally; Helm charts delivered by Argo CD to kind and a
minimal AWS EKS cluster. Correctness of money handling matters more than features or speed.

## Current phase

**M0 done (`v0.0.1`), M1 next.** Milestones M0–M7 are listed in `docs/design-decisions.md`; tasks in `WBS.md`.

## Layout (D-52)

`apps/backend` (Go module: `cmd/`, `internal/`, `migrations/`), `apps/agent` (Python), `apps/web` (Next.js), `infra/`
(compose, Helm, GitOps, Terraform), `test/` (black-box tests against a running stack), `docs/`. Go paths in the docs
are relative to `apps/backend`. Run everything through the root `Makefile`.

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
- **Redis and NATS are never on the money path** (D-42, D-43). Budgets, idempotency and payment state live only in
  Postgres. Redis fails open; every NATS consumer is idempotent on `event_id`; events reach NATS only via the outbox.
- **Minimum resources (D-46).** Every pod has small requests/limits; don't add replicas, nodes, NAT, load balancers or
  operators without a decision row. Destroy EKS after demos.
- **Personal AWS only (D-46).** Never use a company/Bamboo AWS account or profile (`bamboo.*`) for this project — not
  for testing, not "just to check". Use `AWS_PROFILE=agentpay`; Terraform's `allowed_account_ids` must match.
- **GitOps (D-50).** Never `helm install` or `kubectl apply` app resources on EKS by hand; change `infra/gitops/` and
  merge. Argo CD self-heal reverts manual drift. Secrets never go into git (D-48).
- **Stay inside D-07.** No Kafka, service mesh, mainnet, or new services without a decision row.
- **Own framework (D-29):** stdlib first; **Gin** is the one allowed web framework (HTTP routing/middleware only);
  no ORMs, DI containers, UI kits or agent frameworks.
- **70 % OOP / 30 % functional (D-30):** objects for I/O and orchestration, pure functions for money rules. See
  `docs/coding-standards.md`.
- **No `time.Now()` outside `internal/clock`** (D-32).
- Cite decision IDs in code where they explain why (`// D-14: SUBMITTED is durable before the call`).
- Every safety check needs a test that proves it can fail (D-35).
- **Demo code is sandbox-only (D-51):** `internal/demo` runs only with `DEMO_MODE=true` and goes through the real
  purchase API — never a shortcut around policy, budget or the ledger.
- **Removed features stay removed** (webhooks, MCP, approvals, marketplace admin, tracing, k6): they're post-1.0.

## On every meaningful change

- `CHANGELOG.md`: add an entry under `[Unreleased]`.
- `memory.md`: record non-obvious reasoning, gotchas, and failed approaches (newest first).
- `WBS.md`: tick leaves with the PR number; update the progress table.
- At each milestone exit, re-read the docs against the code (docs drift from the plan, not the code).

## Git

- Author and committer: `bibekgupta3333 <bibekgupta3333@gmail.com>` only. **No `Co-Authored-By` trailers** (D-40).
- **Small, logical commits.** Split a large change into commits that each do one thing and build and pass tests on
  their own (e.g. migration → repository → service → handler → docs). **Merging = fast-forward from the command line**,
  never GitHub's squash/rebase buttons (they rewrite commits and set the committer to GitHub):
  `git rebase origin/main && git rebase --exec 'make all' origin/main && git push origin HEAD:main`. GitHub then
  marks the PR merged. Every commit on `main` keeps the owner as author *and* committer (D-40).
- **Bot PRs (Dependabot) are never merged as-is:** reapply the change as our own commit and close the bot PR, so
  every commit on `main` is authored by the owner (D-40).
- Conventional Commits; branch `feat/<topic>`, `fix/<topic>`, `docs/<topic>`. **No WBS IDs in commit messages or PR
  titles.**

## Commands

Targets that exist today (`make help`):

- `make help`: list targets
- `make all`: fmt-check, vet, lint, test, build
- `make fmt` / `make fmt-check` / `make vet` / `make lint`: format, check formatting, `go vet`, golangci-lint
- `make test` / `make race` / `make test-integration` (needs `make up`: Postgres, Redis, NATS)
- `make build`: `agentpayd`, `demo-merchant`, `mockfacilitator` into `bin/`
- `make up` / `make down` (`V=1` also deletes volumes): docker compose stack (Postgres, Redis, NATS today;
  `agentpayd`, `demo-merchant`, `mockfacilitator` added in M1, `web` in M5)
- `make migrate`: apply migrations (`agentpayd migrate`)
- `make audit`: run the ledger/budget invariant queries (INV-1..INV-6); a stub until M2
- `make clean`: remove `bin/`

Planned targets, not in the Makefile yet:

- `make agent-demo`: run the Python research agent against the local stack (added in M1)
- `make demo`: run the four demo scenarios (non-zero exit on any failed check) (added in M5)
- `make helm-lint` / `make kind-up` / `make deploy-kind` / `make kind-down`: Helm chart on kind (added in M6)
- `make chart-push`: package and push the chart to `oci://ghcr.io/bibekgupta3333/charts` (added in M6)
- `make kind-argocd`: rehearse the Argo CD GitOps layout on kind (added in M6)
- `make eks-up` / `make argocd-ui` / `make eks-down`: minimal AWS EKS with Argo CD (always `eks-down` after a demo);
  deploying = merging the version-bump PR in `infra/gitops/eks/` (added in M6)
