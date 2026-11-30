import http.client
import json
import os
import sys
import time
import uuid


def request(host, path, *, token=None, data=None, key=None, expected=200):
    headers = {}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if key:
        headers["Idempotency-Key"] = key
    body = None
    if data is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(data)

    method = "POST" if body is not None else "GET"
    conn = http.client.HTTPConnection(host, timeout=35 if data is not None else 4)
    try:
        conn.request(method, path, body, headers)
        response = conn.getresponse()
        if response.status != expected:
            raise RuntimeError(f"{method} {path} returned HTTP {response.status}")
        if method == "POST":
            return json.load(response)
    finally:
        conn.close()


def wait_ready(host):
    deadline = time.monotonic() + 50
    while time.monotonic() < deadline:
        try:
            request(host, "/readyz")
            return
        except (OSError, http.client.HTTPException, RuntimeError):
            time.sleep(2)
    raise RuntimeError(f"{host} did not become ready")


def purchase(api, admin_token):
    run_id = uuid.uuid4().hex
    buyer = request(api, "/v1/admin/agents", token=admin_token,
                    data={"name": f"Chart smoke {run_id}"}, expected=201)
    buyer_id = str(uuid.UUID(buyer["agent"]["id"]))
    buyer_key = buyer["api_key"]
    if not isinstance(buyer_key, str) or not buyer_key:
        raise RuntimeError("agent creation did not return an API key")

    # Migration 0002 seeds this market-data service at 50,000 atomic units.
    service_id = "0193a0b1-1111-7000-8000-000000000001"
    request(api, f"/v1/admin/agents/{buyer_id}/fund", token=admin_token,
            data={"amount": "50000"}, key=f"fund-{run_id}")
    result = request(api, "/v1/purchases", token=buyer_key, key=f"purchase-{run_id}",
                     data={
                         "service_id": service_id,
                         "max_amount": "50000",
                         "request": {"method": "GET", "path": "/", "query": {"ticker": "ETH"}},
                     })
    payment = result["payment"]
    if payment["state"] != "SETTLED" or payment["service_id"] != service_id or payment["amount"] != "50000":
        raise RuntimeError("mock purchase did not settle for the expected service and amount")
    if result["response"]["status"] != 200 or result["response"]["body"]["ticker"] != "ETH":
        raise RuntimeError("mock purchase did not return the expected merchant response")
    print("Mock purchase settled and returned market data")


def main():
    api = os.environ["API_HOST"]
    wait_ready(api)
    wait_ready(os.environ["GATEWAY_HOST"])
    print("API and gateway are ready")
    if os.environ["SMOKE_PURCHASE"] == "true":
        purchase(api, os.environ["AGENTPAY_ADMIN_TOKEN"])


try:
    main()
except RuntimeError as error:
    # Only errors constructed above are printed. Responses can contain API keys.
    sys.exit(str(error))
except (OSError, http.client.HTTPException, ValueError, KeyError, TypeError, AttributeError):
    sys.exit("Smoke check failed while calling the service or reading its response")
