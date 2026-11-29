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

A scripted agent that buys market data, news and sentiment for a ticker ($0.05 + $0.02 + $0.15 = $0.22 on the
seeded catalog) and prints per-item price and status, total spent and the remaining budget:

```bash
export AGENTPAY_API_KEY=apk_test_...          # read from the environment only, never printed
make agent-demo TICKER=ETH                     # AGENTPAY_BASE_URL defaults to http://localhost:18080
# or: python -m agentpay.research_agent --base-url http://localhost:18080 --ticker ETH \
#       --services market-data,news,sentiment
```

Services are chosen by catalog key (the last segment of `gateway_url`) within the available budget. Each item has
its own `Idempotency-Key`; only `retryable` errors are retried, always with the same key. Denials such as
`per_tx_max` or `insufficient_budget` are reported, not retried. It needs the purchase API on the local stack, which
lands later in M1; until then `make agent-demo` fails to connect. The live smoke test runs with
`AGENTPAY_INTEGRATION=1 AGENTPAY_API_KEY=... pytest -m integration`.

## Development

```bash
make agent-venv   # apps/agent/.venv with the dev extras
make agent-lint   # ruff check + ruff format --check
make agent-test   # unit tests (tests marked `integration` need `make up`)
```
