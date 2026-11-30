"""Buy one market-data response from a local stack running with FACILITATOR=public."""

from __future__ import annotations

import argparse
import os
import re
import sys
from collections.abc import Sequence

from httpx import InvalidURL

from agentpay.client import AgentPayClient
from agentpay.errors import AgentPayError
from agentpay.planning import service_key

AMOUNT = 50_000
NETWORK = "eip155:84532"
USDC_ASSET = "0x036cbd53842c5426634e7929541ec2318f3dcf7e"
MARKET_DATA = "/paid/market-data"
TX_HASH = re.compile(r"0x[0-9a-fA-F]{64}")


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument(
        "--public-testnet",
        action="store_true",
        required=True,
        help="Confirm one 50,000-unit Base Sepolia USDC purchase on a FACILITATOR=public stack.",
    )
    parser.parse_args(argv)

    api_key = os.environ.get("AGENTPAY_API_KEY")
    if not api_key:
        sys.stderr.write("Set AGENTPAY_API_KEY to the funded testnet agent's API key.\n")
        return 2
    base_url = os.environ.get("AGENTPAY_BASE_URL", "http://localhost:18080")

    try:
        with AgentPayClient(base_url, api_key) as client:
            matches = [service for service in client.list_services() if service_key(service) == MARKET_DATA]
            if len(matches) != 1:
                sys.stderr.write("Expected exactly one market-data service in the catalog.\n")
                return 1
            service = matches[0]
            if (
                service.method != "GET"
                or service.price != AMOUNT
                or service.network != NETWORK
                or service.asset.lower() != USDC_ASSET
            ):
                sys.stderr.write("Market data must be a GET priced at 50,000 Base Sepolia USDC units.\n")
                return 1
            purchase = client.purchase(
                service.id,
                {"method": "GET", "path": "/", "query": {"ticker": "ETH"}},
                max_amount=AMOUNT,
            )
    except (AgentPayError, InvalidURL, ValueError):
        # API errors can contain remote text. Keep response details and keys out of logs.
        sys.stderr.write("Testnet smoke failed. Check the agent's payment history before running again.\n")
        return 1

    payment = purchase.payment
    tx_hash = payment.tx_hash
    if (
        purchase.http_status != 200
        or payment.state != "SETTLED"
        or payment.service_id != service.id
        or payment.amount != AMOUNT
        or payment.network != NETWORK
        or payment.asset.lower() != USDC_ASSET
        or tx_hash is None
        or TX_HASH.fullmatch(tx_hash) is None
    ):
        sys.stderr.write(
            "Settlement was not confirmed. Check the agent's payment history before running again.\n"
        )
        return 1
    sys.stdout.write(f"{tx_hash}\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
