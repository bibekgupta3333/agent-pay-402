"""AgentPayClient against an in-process fake API (``httpx.MockTransport``); no network."""

import json
import uuid
from collections.abc import Callable, Iterator
from datetime import UTC, datetime
from typing import Any

import httpx
import pytest

from agentpay import (
    AgentPayClient,
    AgentPayError,
    ApiError,
    IdempotencyConflict,
    InsufficientBudget,
    NotFound,
    PolicyDenied,
    PriceExceedsMax,
    ProtocolError,
    RateLimited,
    RequestInProgress,
    TransportFailure,
    Unauthorized,
)

API_KEY = "apk_test_SECRETSECRETSECRET"
BASE_URL = "http://agentpay.test"

SERVICE: dict[str, Any] = {
    "id": "0193a0b1-1111-7000-8000-000000000001",
    "name": "Market data API",
    "description": "Daily OHLCV for a ticker",
    "method": "GET",
    "gateway_url": "http://localhost:8081/paid/market-data",
    "price": "50000",
    "network": "eip155:84532",
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
    "pay_to": "0x9a1b3c77e0",
    "merchant": {"id": "0193a0b0-0000-7000-8000-000000000001", "name": "Demo Data Co"},
}

PAYMENT: dict[str, Any] = {
    "id": "0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01",
    "state": "SETTLED",
    "service_id": SERVICE["id"],
    "amount": "50000",
    "network": "eip155:84532",
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
    "pay_to": "0x9a1b3c77e0",
    "payer": "0x4f0e21c9a2",
    "tx_hash": "0x8c1de4f0",
    "created_at": "2026-11-28T14:02:10.903Z",
    "settled_at": "2026-11-28T14:02:11.482Z",
}

SETTLED: dict[str, Any] = {
    "payment": PAYMENT,
    "budget": {"available": "312000"},
    "response": {
        "status": 200,
        "headers": {"content-type": "application/json"},
        "body": {"ticker": "ETH", "close": "3412.18"},
    },
}

BUDGET: dict[str, Any] = {
    "agent_id": "0193a0a0-0000-7000-8000-000000000001",
    "status": "active",
    "limit": "1000000",
    "reserved": "50000",
    "spent": "638000",
    "available": "312000",
    "daily": {"limit": "500000", "used": "138000", "resets_at": "2026-11-29T00:00:00.000Z"},
}

Handler = Callable[[httpx.Request], httpx.Response]


class FakeApi:
    """Records every request and answers with a per-test handler."""

    def __init__(self) -> None:
        self.requests: list[httpx.Request] = []
        self.handler: Handler = lambda _req: httpx.Response(500)

    def __call__(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(request)
        return self.handler(request)

    def reply(self, status: int, body: object, headers: dict[str, str] | None = None) -> None:
        self.handler = lambda _req: httpx.Response(status, json=body, headers=headers)


@pytest.fixture
def api() -> FakeApi:
    return FakeApi()


@pytest.fixture
def client(api: FakeApi) -> Iterator[AgentPayClient]:
    with AgentPayClient(BASE_URL, API_KEY, transport=httpx.MockTransport(api)) as c:
        yield c


# --- happy paths -------------------------------------------------------------------------------------------


def test_list_services_sends_bearer_and_parses_money_as_int(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, {"data": [SERVICE], "next_cursor": None})

    services = client.list_services()

    assert len(services) == 1
    svc = services[0]
    assert svc.price == 50_000
    assert isinstance(svc.price, int)
    assert svc.merchant is not None
    assert svc.merchant.name == "Demo Data Co"
    req = api.requests[0]
    assert req.method == "GET"
    assert req.url == f"{BASE_URL}/v1/services"
    assert req.headers["Authorization"] == f"Bearer {API_KEY}"


def test_list_services_follows_cursor(api: FakeApi, client: AgentPayClient) -> None:
    second = {**SERVICE, "id": "0193a0b1-1111-7000-8000-000000000002"}

    def handler(req: httpx.Request) -> httpx.Response:
        if req.url.params.get("cursor") == "c1":
            return httpx.Response(200, json={"data": [second], "next_cursor": None})
        return httpx.Response(200, json={"data": [SERVICE], "next_cursor": "c1"})

    api.handler = handler

    ids = [s.id for s in client.list_services()]

    assert ids == [SERVICE["id"], second["id"]]
    assert len(api.requests) == 2


def test_get_service_quotes_the_id(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SERVICE)

    assert client.get_service(SERVICE["id"]).id == SERVICE["id"]
    client.get_service("../admin/agents")

    assert api.requests[0].url.path == f"/v1/services/{SERVICE['id']}"
    assert api.requests[1].url.raw_path == b"/v1/services/..%2Fadmin%2Fagents"


def test_get_budget(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, BUDGET)

    budget = client.get_budget()

    assert (budget.limit, budget.reserved, budget.spent, budget.available) == (
        1_000_000,
        50_000,
        638_000,
        312_000,
    )
    assert budget.daily is not None
    assert budget.daily.used == 138_000
    assert budget.daily.resets_at == datetime(2026, 11, 29, tzinfo=UTC)
    assert api.requests[0].url.path == "/v1/budget"


def test_get_budget_without_daily_limit(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, {**BUDGET, "daily": None})

    assert client.get_budget().daily is None


def test_purchase_settled(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SETTLED)

    result = client.purchase(SERVICE["id"], {"method": "GET", "path": "/", "query": {"ticker": "ETH"}})

    assert result.payment.state == "SETTLED"
    assert result.payment.amount == 50_000
    assert result.available == 312_000
    assert result.response is not None
    assert result.response.body == {"ticker": "ETH", "close": "3412.18"}
    assert result.is_final
    assert not result.replayed
    req = api.requests[0]
    assert req.method == "POST"
    assert req.url.path == "/v1/purchases"
    assert json.loads(req.content) == {
        "service_id": SERVICE["id"],
        "request": {"method": "GET", "path": "/", "query": {"ticker": "ETH"}},
    }


def test_purchase_sends_max_amount_as_canonical_string(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SETTLED)

    client.purchase(SERVICE["id"], max_amount=50_000)

    assert json.loads(api.requests[0].content)["max_amount"] == "50000"


@pytest.mark.parametrize("bad", [0, -1, 0.05, True, 10**18])
def test_purchase_rejects_bad_max_amount_before_sending(
    api: FakeApi, client: AgentPayClient, bad: object
) -> None:
    with pytest.raises((TypeError, ValueError)):
        client.purchase(SERVICE["id"], max_amount=bad)  # type: ignore[arg-type]
    assert api.requests == []


def test_purchase_unknown_is_accepted_not_final(api: FakeApi, client: AgentPayClient) -> None:
    unknown = {**PAYMENT, "state": "UNKNOWN", "tx_hash": None, "settled_at": None}
    api.reply(202, {"payment": unknown})

    result = client.purchase(SERVICE["id"])

    assert result.http_status == 202
    assert not result.is_final
    assert result.response is None
    assert result.available is None
    assert result.payment.settled_at is None


def test_get_purchase(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SETTLED)

    result = client.get_purchase(PAYMENT["id"])

    assert result.payment.id == PAYMENT["id"]
    assert result.idempotency_key is None
    assert api.requests[0].url.path == f"/v1/purchases/{PAYMENT['id']}"
    assert "Idempotency-Key" not in api.requests[0].headers


# --- idempotency (D-15) ------------------------------------------------------------------------------------


def test_purchase_generates_uuid4_key_and_returns_it(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SETTLED)

    first = client.purchase(SERVICE["id"])
    second = client.purchase(SERVICE["id"])

    sent = [r.headers["Idempotency-Key"] for r in api.requests]
    assert first.idempotency_key == sent[0]
    assert uuid.UUID(sent[0]).version == 4
    assert sent[0] != sent[1], "each new purchase gets its own key"
    assert second.idempotency_key == sent[1]


def test_purchase_reuses_given_key_and_reports_replay(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, SETTLED, headers={"Idempotent-Replayed": "true"})

    result = client.purchase(SERVICE["id"], idempotency_key="research-run-42-step-3")
    retry = client.purchase(SERVICE["id"], idempotency_key=result.idempotency_key)

    assert [r.headers["Idempotency-Key"] for r in api.requests] == ["research-run-42-step-3"] * 2
    assert retry.replayed


def test_timeout_keeps_the_key_for_a_safe_retry(api: FakeApi, client: AgentPayClient) -> None:
    def timeout(req: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=req)

    api.handler = timeout
    with pytest.raises(TransportFailure) as caught:
        client.purchase(SERVICE["id"])
    key = caught.value.idempotency_key
    assert key == api.requests[0].headers["Idempotency-Key"]

    api.reply(200, SETTLED, headers={"Idempotent-Replayed": "true"})
    retry = client.purchase(SERVICE["id"], idempotency_key=key)

    assert api.requests[1].headers["Idempotency-Key"] == key
    assert retry.replayed


@pytest.mark.parametrize("bad", ["", "x" * 129, "line\nbreak", "naïve"])
def test_purchase_rejects_invalid_key_before_sending(api: FakeApi, client: AgentPayClient, bad: str) -> None:
    with pytest.raises(ValueError, match="idempotency_key"):
        client.purchase(SERVICE["id"], idempotency_key=bad)
    assert api.requests == []


@pytest.mark.parametrize(
    "error",
    [
        lambda req: httpx.DecodingError("bad gzip", request=req),
        lambda req: httpx.TooManyRedirects("loop", request=req),
    ],
)
def test_unusable_reply_is_a_protocol_error_carrying_the_key(
    api: FakeApi, client: AgentPayClient, error: Callable[[httpx.Request], httpx.RequestError]
) -> None:
    def fail(req: httpx.Request) -> httpx.Response:
        raise error(req)

    api.handler = fail
    with pytest.raises(ProtocolError) as caught:
        client.purchase(SERVICE["id"])

    assert caught.value.idempotency_key == api.requests[0].headers["Idempotency-Key"]


# --- contract violations -----------------------------------------------------------------------------------


@pytest.mark.parametrize("price", [50000, 0.05, "0.05", "050000", "5e4", "0", "-50000"])
def test_service_with_non_canonical_price_is_a_protocol_error(
    api: FakeApi, client: AgentPayClient, price: object
) -> None:
    api.reply(200, {"data": [{**SERVICE, "price": price}], "next_cursor": None})

    with pytest.raises(ProtocolError, match=r"canonical|positive"):
        client.list_services()


def test_purchase_with_float_amount_is_a_protocol_error_carrying_the_key(
    api: FakeApi, client: AgentPayClient
) -> None:
    api.reply(200, {**SETTLED, "payment": {**PAYMENT, "amount": 0.05}})

    with pytest.raises(ProtocolError) as caught:
        client.purchase(SERVICE["id"], idempotency_key="k-1")

    assert caught.value.idempotency_key == "k-1"


@pytest.mark.parametrize("amount", ["0", "-50000"])
def test_purchase_with_non_positive_amount_is_a_protocol_error(
    api: FakeApi, client: AgentPayClient, amount: str
) -> None:
    api.reply(200, {**SETTLED, "payment": {**PAYMENT, "amount": amount}})

    with pytest.raises(ProtocolError, match="positive"):
        client.purchase(SERVICE["id"])


def test_non_json_success_is_a_protocol_error(api: FakeApi, client: AgentPayClient) -> None:
    api.handler = lambda _req: httpx.Response(200, text="<html>")

    with pytest.raises(ProtocolError):
        client.get_budget()


def test_non_problem_error_falls_back_to_api_error(api: FakeApi, client: AgentPayClient) -> None:
    api.handler = lambda _req: httpx.Response(503, text="upstream connect error")

    with pytest.raises(ApiError) as caught:
        client.get_budget()

    assert caught.value.status == 503
    assert caught.value.code is None


# --- problem+json -> typed exceptions (D-33) ---------------------------------------------------------------


def problem(status: int, code: str, **extra: object) -> dict[str, object]:
    return {
        "type": f"https://agentpay.dev/problems/{code}",
        "title": code.replace("_", " ").capitalize(),
        "status": status,
        "code": code,
        "detail": f"{code} detail",
        "instance": "/v1/purchases",
        "request_id": "7f3c9a1e-2b44-4d0e-9f51-0c8e2a6b1d77",
        **extra,
    }


@pytest.mark.parametrize(
    ("status", "code", "exc"),
    [
        (422, "insufficient_budget", InsufficientBudget),
        (422, "policy_denied", PolicyDenied),
        (409, "idempotency_conflict", IdempotencyConflict),
        (409, "request_in_progress", RequestInProgress),
        (429, "rate_limited", RateLimited),
        (404, "not_found", NotFound),
        (401, "unauthenticated", Unauthorized),
        (403, "forbidden", Unauthorized),
        (422, "price_exceeds_max", PriceExceedsMax),
        (502, "upstream_failed", ApiError),
        (502, "payment_failed", ApiError),
        (400, "invalid_request", ApiError),
        (500, "internal", ApiError),
        (418, "brand_new_code", ApiError),
    ],
)
def test_problem_code_maps_to_exception(
    api: FakeApi, client: AgentPayClient, status: int, code: str, exc: type[ApiError]
) -> None:
    api.reply(
        status,
        problem(status, code, payment_id=PAYMENT["id"]),
        headers={"Content-Type": "application/problem+json"},
    )

    with pytest.raises(AgentPayError) as caught:
        client.purchase(SERVICE["id"], idempotency_key="key-1")

    err = caught.value
    assert type(err) is exc
    assert isinstance(err, ApiError)
    assert err.code == code
    assert err.status == status
    assert err.detail == f"{code} detail"
    assert err.request_id == "7f3c9a1e-2b44-4d0e-9f51-0c8e2a6b1d77"
    assert err.payment_id == PAYMENT["id"]
    assert err.idempotency_key == "key-1"


@pytest.mark.parametrize(
    ("status", "code", "retryable"),
    [
        (503, "not_ready", True),
        (500, "internal", True),
        (409, "request_in_progress", True),
        (429, "rate_limited", True),
        (422, "insufficient_budget", False),
        (422, "policy_denied", False),
        (422, "price_exceeds_max", False),
        (502, "upstream_failed", False),
        (502, "payment_failed", False),
        (409, "idempotency_conflict", False),
        (400, "invalid_request", False),
        (404, "not_found", False),
        (401, "unauthenticated", False),
        (418, "brand_new_code", False),
    ],
)
def test_retryable_is_derived_from_code(
    api: FakeApi, client: AgentPayClient, status: int, code: str, retryable: bool
) -> None:
    api.reply(status, problem(status, code))

    with pytest.raises(ApiError) as caught:
        client.purchase(SERVICE["id"], idempotency_key="key-r")

    assert caught.value.retryable is retryable
    assert caught.value.idempotency_key == "key-r"


def test_non_problem_error_is_not_retryable(api: FakeApi, client: AgentPayClient) -> None:
    api.handler = lambda _req: httpx.Response(503, text="upstream connect error")

    with pytest.raises(ApiError) as caught:
        client.get_budget()

    assert not caught.value.retryable


def test_mapping_uses_code_not_status(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(500, problem(500, "not_found"), headers={"Content-Type": "application/problem+json"})

    with pytest.raises(NotFound):
        client.get_budget()


def test_policy_denied_exposes_reason(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(422, problem(422, "policy_denied", reason="daily_limit"))

    with pytest.raises(PolicyDenied) as caught:
        client.purchase(SERVICE["id"])

    assert caught.value.reason == "daily_limit"


@pytest.mark.parametrize(
    ("status", "code", "exc"),
    [(409, "request_in_progress", RequestInProgress), (429, "rate_limited", RateLimited)],
)
def test_retry_after_is_parsed(
    api: FakeApi, client: AgentPayClient, status: int, code: str, exc: type[ApiError]
) -> None:
    api.reply(status, problem(status, code), headers={"Retry-After": "2"})

    with pytest.raises(exc) as caught:
        client.purchase(SERVICE["id"], idempotency_key="key-2")

    assert caught.value.retry_after == 2
    assert caught.value.idempotency_key == "key-2"


@pytest.mark.parametrize("header", ["", "soon", "-1", "1.5", "Wed, 21 Oct 2026 07:28:00 GMT"])
def test_unusable_retry_after_is_none(api: FakeApi, client: AgentPayClient, header: str) -> None:
    api.reply(429, problem(429, "rate_limited"), headers={"Retry-After": header})

    with pytest.raises(RateLimited) as caught:
        client.get_budget()

    assert caught.value.retry_after is None


def test_request_id_falls_back_to_header(api: FakeApi, client: AgentPayClient) -> None:
    api.handler = lambda _req: httpx.Response(502, text="bad gateway", headers={"X-Request-Id": "req-9"})

    with pytest.raises(ApiError) as caught:
        client.get_budget()

    assert caught.value.request_id == "req-9"
    assert caught.value.problem == {}


# --- secrets (D-20) ----------------------------------------------------------------------------------------


def test_repr_redacts_api_key(client: AgentPayClient) -> None:
    text = repr(client)

    assert API_KEY not in text
    assert "SECRET" not in text
    assert "***" in text
    assert BASE_URL in text


def test_transport_failure_does_not_leak_api_key(api: FakeApi, client: AgentPayClient) -> None:
    def refuse(req: httpx.Request) -> httpx.Response:
        raise httpx.ConnectError("refused", request=req)

    api.handler = refuse
    with pytest.raises(TransportFailure) as caught:
        client.get_budget()

    assert API_KEY not in str(caught.value)
    assert API_KEY not in repr(caught.value)


def test_transport_failure_is_retryable_with_its_key(api: FakeApi, client: AgentPayClient) -> None:
    def timeout(req: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=req)

    api.handler = timeout
    with pytest.raises(TransportFailure) as caught:
        client.purchase(SERVICE["id"], idempotency_key="key-t")

    assert caught.value.retryable is True
    assert caught.value.idempotency_key == "key-t"


def test_protocol_error_is_not_retryable(api: FakeApi, client: AgentPayClient) -> None:
    api.reply(200, {"payment": {"id": "x"}})

    with pytest.raises(ProtocolError) as caught:
        client.purchase(SERVICE["id"], idempotency_key="key-p")

    assert caught.value.retryable is False


@pytest.mark.parametrize("bad", ["", " apk_test_x", "apk_test_x\n"])
def test_rejects_malformed_api_key(bad: str) -> None:
    with pytest.raises(ValueError, match="api_key") as caught:
        AgentPayClient(BASE_URL, bad)
    assert bad.strip() == "" or bad.strip() not in str(caught.value)
