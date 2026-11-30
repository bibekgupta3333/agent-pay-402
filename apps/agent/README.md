# agentpay (Python)

Python 3.12 client for the AgentPay agent API ([docs/api-design.md](../../docs/api-design.md) §2). Dependencies are
the standard library and `httpx` only (D-29). Money is always `int` atomic USDC units (D-08).

```python
from agentpay import AgentPayClient, InsufficientBudget, format_usdc

with AgentPayClient("http://localhost:8080", api_key) as client:
    service = client.list_services()[0]
    try:
        purchase = client.purchase(service.id, {"method": "GET", "path": "/", "query": {"ticker": "ETH"}})
        print(purchase.payment.state, format_usdc(purchase.payment.amount))
    except InsufficientBudget as err:
        ...  # err.code == "insufficient_budget"; err.idempotency_key is the key that was sent
```

`purchase()` generates an `Idempotency-Key` when none is given and returns it on the result and on every error it
raises, so a retry after a timeout reuses the same key and never pays twice (D-15). Server errors
(`application/problem+json`, D-33) become typed exceptions chosen by their `code`.

## Research agent

A scripted agent that buys market data, news and sentiment for a ticker ($0.02 + $0.05 + $0.15 = $0.22 on the
seeded catalog) and prints per-item price and status, total spent and a remaining amount.

For the M1 local mock stack, create an agent key and pass a starting amount in atomic USDC units:

```bash
make agent-venv
export AGENTPAY_API_KEY=apk_test_...
apps/agent/.venv/bin/python -m agentpay.research_agent --ticker ETH --sandbox-planning-budget 1000000
```

The option uses $1.00 as the starting point for a local estimate and skips the M2 `GET /v1/budget` reads.
Every planned purchase still goes through the API, even if the estimate goes below zero. The estimate subtracts
settled amounts and the catalog price of pending purchases. It provides no budget or policy enforcement.
Without the option, the agent reads the server budget and reports an error if the initial read fails.

With budget and policy endpoints available, the demo story (docs/demo.md) adds the $0.80 premium report.
The agent sends it like any other item and the server refuses it with the demo agent's $0.50 per-purchase max:

```console
$ python -m agentpay.research_agent --ticker ETH --services market-data,news,sentiment,premium-report
Research report for ETH
  /paid/news               $0.02  SETTLED
  /paid/market-data        $0.05  SETTLED
  /paid/sentiment          $0.15  SETTLED
  /paid/premium-report     $0.80  DENIED (per_tx_max)
Total spent: $0.22
Remaining budget: $0.78
```

- `--services` takes gateway paths (`/paid/news`) or short names (`news` means `/paid/news`); services are matched
  on that path, never on price or name. Items are bought cheapest first; the server decides budget (D-12) and
  policy (D-22), and every answer is reported.
- Each item has its own `Idempotency-Key`, reused on every retry. By default only answers where nothing was stored
  are retried (`rate_limited`, `request_in_progress`, `not_ready`). `--retry-unknown` also retries lost responses
  and `500 internal`; it is safe only once the server stores idempotency keys (M2). A lost response that is not
  retried is reported as `UNKNOWN (outcome unknown)` with its key and counted under Pending.
- Exit codes: 0 done (denials included), 1 an item or the run errored, 2 bad usage or no API key.
- With the mock stack running and `AGENTPAY_API_KEY` exported, run the live smoke from the repo root with
  `AGENTPAY_INTEGRATION=1 apps/agent/.venv/bin/python -m pytest apps/agent/tests -m integration`.

## Development

```bash
make agent-venv   # apps/agent/.venv with the dev extras
make agent-lint   # ruff check + ruff format --check
make agent-test   # unit tests (tests marked `integration` need `make up`)
```
