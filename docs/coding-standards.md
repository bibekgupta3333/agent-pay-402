# Coding Standards

> Binding: D-29 ("own framework" rule) and D-30 (70 % OOP / 30 % functional) in
> [`design-decisions.md`](design-decisions.md). Goal: code a reviewer can read top to bottom without a framework manual.

## 1. The split: 70 % object-oriented, 30 % functional

The rule of thumb: **things that do I/O or hold dependencies are objects; rules about money are functions.**

| Use OOP (structs + methods + interfaces) for | Use pure functions for |
|----------------------------------------------|------------------------|
| Services/orchestrators (`payment.Broker`, `gateway.Proxy`, `reconcile.Worker`) | Money math and formatting (`money.Parse`, `Amount.Add`) |
| Repositories (`payment.Repository`, `ledger.Store`) | x402 encode/decode (`x402.EncodeRequired`, `x402.DecodePayload`) |
| Adapters (`facilitator.HTTPClient`, `evm.USDC`, `signer.KeyStore`) | State transitions (`payment.Next(state, event)`) |
| HTTP handlers (`httpapi.PurchaseHandler`) | Policy evaluation (`policy.Evaluate(p, req, usage)`) |
| Workers with lifecycles (`outbox.Relay`, `events.Consumer`) | Ledger posting builders (`ledger.ReservePostings(agent, amt)`) |
| Infra adapters (`ratelimit.RedisLimiter`, `events.JetStream`) | Token-bucket math (`ratelimit.Refill(state, now, rate)`), subject names (`events.Subject(t)`) |
| `demo.Runner` (drives scenarios through the real API) | Demo scenario scripts and checks (`demo.Check(expected, actual)`) |

A pure function: no I/O, no globals, no clock (take `now time.Time`), no randomness (take the bytes), returns values
and errors. Pure code gets **table-driven tests** and needs no mocks.

## 2. Go

### Shape of a module

```go
// Interface is declared by the consumer, kept small.
type Facilitator interface {
    Verify(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.VerifyResult, error)
    Settle(ctx context.Context, p x402.PaymentPayload, r x402.PaymentRequirements) (x402.SettleResult, error)
}

// Object: holds dependencies, built by a constructor, methods do the work.
type Broker struct {
    payments    Repository
    budgets     BudgetReserver
    signer      signer.Signer
    seller      SellerClient
    clock       clock.Clock
    log         *slog.Logger
}

func NewBroker(deps BrokerDeps) *Broker { /* validate, assign */ }

func (b *Broker) Purchase(ctx context.Context, req PurchaseRequest) (Purchase, error) {
    // orchestration only: each step calls a pure rule or an adapter
}

// Pure rule: no receiver state, no I/O.
func Next(s State, e Event) (State, error) { /* transition table lookup */ }
```

### Rules

- **Gin for HTTP, stdlib for the rest.** Gin routing and middleware (`r.POST("/v1/purchases", h.Create)`, handlers
  are methods on a handler struct taking `*gin.Context`), `log/slog`,
  `encoding/json`, `crypto/*`. Allowed extra deps: `gin-gonic/gin` (HTTP only), `pgx/v5`, `go-ethereum` (crypto/ABI/RPC only), `go-redis/v9` (D-42),
  `nats.go` (D-43), `prometheus/client_golang`. Wrap Redis and NATS behind small interfaces
  (`ratelimit.Limiter`, `cache.Cache`, `events.Publisher`) so domain code and tests never import the clients. Anything else needs a row in design-decisions.md.
- **No other frameworks:** Gin only (no Echo/Fiber/chi), no ORM, no DI container, no code generators except `go generate` for mocks if
  ever needed (prefer hand-written fakes).
- **Constructor injection.** `NewX(deps)`; no package-level mutable state, no `init()` side effects.
- **Interfaces at the consumer**, 1–3 methods. Don't export an interface just to mock a struct you own.
- **Context first**, errors last. Wrap errors with `fmt.Errorf("reserve budget: %w", err)`. Domain errors are
  sentinel values or typed errors (`ErrInsufficientBudget`) mapped to problem+json codes in `httpapi` only (D-33).
- **Money is `money.Amount`** (int64 atomic units, D-08). Never `float64`, never `int` for money. JSON as string.
- **Time from `clock.Clock`** (D-32). `time.Now()` is banned outside `internal/clock` (lint rule).
- **Transactions via `store.WithTx(ctx, func(tx pgx.Tx) error)`**. Money-moving writes never span two transactions.
- **Cite decisions** in comments where they explain *why*: `// D-14: persist SUBMITTED before calling the seller.`
- Files ≤ ~400 lines, functions ≤ ~60 lines. Package names are nouns (`ledger`, `policy`), no `util`/`common`.
- `gofmt`, `go vet`, `golangci-lint` (config in repo) must pass.

### Naming

| Kind | Example |
|------|---------|
| Struct (object) | `Broker`, `Proxy`, `Dispatcher`, `PostgresRepository` |
| Constructor | `NewBroker`, `NewPostgresRepository` |
| Pure func | `Evaluate`, `Next`, `ReservePostings`, `EncodeRequired` |
| Interface | role nouns: `Signer`, `Facilitator`, `Repository`, `Clock` |
| Errors | `ErrInsufficientBudget`, `ErrIllegalTransition` |

## 3. Python (`apps/agent/`)

- Python 3.12, type hints everywhere, `ruff` + `pytest`. Deps: `httpx` (+ optional `anthropic`). No agent frameworks.
- **Classes** for clients and agents (`AgentPayClient`, `ResearchAgent`, `BudgetPlanner`); **pure functions** for
  planning rules (`choose_services(budget, catalog) -> list[Service]`).
- `@dataclass(frozen=True)` for value objects (`Service`, `Purchase`). Money as `int` atomic units; format only at
  display.

## 4. TypeScript (`apps/web/`)

- Next.js App Router, strict TypeScript, ESLint. **No UI kit**: own components in `apps/web/components/` (`Table`, `Chip`,
  `KpiTile`, `BarChart` as SVG), CSS modules.
- Components are functions (React's model); data access lives in small classes or modules (`AdminApiClient`) so pages
  stay thin. Money arrives as atomic-unit strings and is formatted with `BigInt` (never `Number` arithmetic on money).

## 5. Helm and Terraform

- Helm templates stay boring: one Deployment/Service per file, shared labels and probes in `_helpers.tpl`, no logic
  beyond `if .Values.x.enabled`. Every value is documented in `values.yaml` and typed in `values.schema.json`.
- Every container sets `resources.requests` and `limits`, probes and `securityContext.runAsNonRoot: true`.
- Terraform: one root module in `infra/terraform/eks`, pinned provider versions, no hand-made resources in the
  console.

## 6. Commits and reviews

- Conventional Commits (`feat:`, `fix:`, `docs:`, `test:`, `chore:`, `refactor:`), no WBS IDs in commit messages or PR titles
  (`feat(ledger): posting trigger`).
- Author **and** committer: `bibekgupta3333 <bibekgupta3333@gmail.com>`; no co-author trailers (D-40).
- Every PR: CHANGELOG entry under `[Unreleased]`, WBS boxes ticked, `memory.md` entry if something was non-obvious.
