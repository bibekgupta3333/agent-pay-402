"""The seeded demo catalog (docs/data-model.md §2.2) as test data."""

from typing import Any

from agentpay import Service

_PRICES = {
    "market-data": ("1", "Market data API", "50000"),
    "fundamentals": ("2", "Fundamentals API", "100000"),
    "news": ("3", "News API", "20000"),
    "sentiment": ("4", "Sentiment API", "150000"),
    "premium-report": ("5", "Premium report", "800000"),
}


def service_json(key: str, price: str | None = None) -> dict[str, Any]:
    n, name, seed_price = _PRICES[key]
    return {
        "id": f"0193a0b1-1111-7000-8000-00000000000{n}",
        "name": name,
        "description": f"{name} for a ticker",
        "method": "GET",
        "gateway_url": f"http://localhost:8081/paid/{key}",
        "price": price or seed_price,
        "network": "eip155:84532",
        "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
        "pay_to": "0x9a1b3c00000000000000000000000000000077e0",
        "merchant": {"id": "0193a0b0-0000-7000-8000-000000000001", "name": "Demo Data Co"},
    }


CATALOG_JSON: list[dict[str, Any]] = [service_json(k) for k in _PRICES]
CATALOG: list[Service] = [Service.from_json(s) for s in CATALOG_JSON]
