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

## Development

```bash
make agent-venv   # apps/agent/.venv with the dev extras
make agent-lint   # ruff check + ruff format --check
make agent-test   # unit tests (tests marked `integration` need `make up`)
```
