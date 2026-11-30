"""ResearchAgent against an in-process fake API (``httpx.MockTransport``); no network."""

import io
import json
import os
from collections.abc import Callable, Iterator
from typing import Any

import httpx
import pytest

from agentpay import (
    AgentPayClient,
    AgentPayError,
    ApiError,
    PolicyDenied,
    ProtocolError,
    RateLimited,
    RequestInProgress,
    TransportFailure,
)
from agentpay.planning import ServicePlanner
from agentpay.research_agent import (
    DENIED,
    ERROR,
    FAILED,
    SETTLED,
    SKIPPED,
    UNKNOWN,
    ItemResult,
    Report,
    ResearchAgent,
    format_report,
    main,
    retry_delay,
    should_retry,
)
from catalog import CATALOG_JSON

API_KEY = "apk_test_SECRETSECRETSECRET"
BASE_URL = "http://agentpay.test"
PRICES = {s["id"]: int(s["price"]) for s in CATALOG_JSON}
KEYS = {s["id"]: s["gateway_url"].rsplit("/", 1)[-1] for s in CATALOG_JSON}

Fault = Callable[[httpx.Request, int], httpx.Response | None]


def problem(status: int, code: str, **extra: object) -> dict[str, Any]:
    return {
        "type": f"https://agentpay.dev/problems/{code}",
        "title": code,
        "status": status,
        "code": code,
        **extra,
    }


class FakeAgentApi:
    """A tiny agent API: catalog, budget and purchases that settle and spend from the budget.

    ``faults[kind]`` may answer a purchase instead (called with the request and the attempt number, 1-based);
    returning None lets the purchase settle normally.
    """

    def __init__(self, available: int = 1_000_000, per_tx_max: int | None = None) -> None:
        self.available = available
        self.per_tx_max = per_tx_max
        self.spent = 0
        self.faults: dict[str, Fault] = {}
        self.purchases: list[httpx.Request] = []
        self.requests: list[httpx.Request] = []

    def __call__(self, request: httpx.Request) -> httpx.Response:
        self.requests.append(request)
        if request.method == "GET" and request.url.path == "/v1/services":
            return httpx.Response(200, json={"data": CATALOG_JSON, "next_cursor": None})
        if request.method == "GET" and request.url.path == "/v1/budget":
            return httpx.Response(200, json=self._budget())
        if request.method == "POST" and request.url.path == "/v1/purchases":
            return self._purchase(request)
        return httpx.Response(404, json=problem(404, "not_found"))

    def attempts(self, kind: str) -> list[httpx.Request]:
        return [r for r in self.purchases if KEYS[json.loads(r.content)["service_id"]] == kind]

    def _purchase(self, request: httpx.Request) -> httpx.Response:
        self.purchases.append(request)
        body = json.loads(request.content)
        kind = KEYS[body["service_id"]]
        fault = self.faults.get(kind)
        if fault is not None:
            reply = fault(request, len(self.attempts(kind)))
            if reply is not None:
                return reply
        price = PRICES[body["service_id"]]
        if self.per_tx_max is not None and price > self.per_tx_max:  # policy before money (D-22)
            denied = problem(422, "policy_denied", reason="per_tx_max", payment_id="pay-denied")
            return httpx.Response(422, json=denied)
        if price > self.available:
            return httpx.Response(422, json=problem(422, "insufficient_budget", payment_id="pay-x"))
        self.available -= price
        self.spent += price
        n = len(self.purchases)
        return httpx.Response(200, json=self._settled(body["service_id"], price, n))

    def _budget(self) -> dict[str, Any]:
        return {
            "agent_id": "0193a0a0-0000-7000-8000-000000000001",
            "status": "active",
            "limit": str(self.available + self.spent),
            "reserved": "0",
            "spent": str(self.spent),
            "available": str(self.available),
            "daily": None,
        }

    def _settled(self, service_id: str, price: int, n: int, state: str = "SETTLED") -> dict[str, Any]:
        return {
            "payment": {
                "id": f"0193a0c4-0000-7000-8000-{n:012d}",
                "state": state,
                "service_id": service_id,
                "amount": str(price),
                "network": "eip155:84532",
                "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
                "pay_to": "0x9a1b3c00000000000000000000000000000077e0",
                "payer": "0x4f0e21c9a2",
                "tx_hash": f"0x{n:064x}" if state == "SETTLED" else None,
                "created_at": "2026-11-28T14:02:10.903Z",
                "settled_at": "2026-11-28T14:02:11.482Z" if state == "SETTLED" else None,
            },
            "budget": {"available": str(self.available)},
            "response": {
                "status": 200,
                "headers": {"content-type": "application/json"},
                "body": {"ok": True},
            },
        }


@pytest.fixture
def api() -> FakeAgentApi:
    return FakeAgentApi()


@pytest.fixture
def client(api: FakeAgentApi) -> Iterator[AgentPayClient]:
    with AgentPayClient(BASE_URL, API_KEY, transport=httpx.MockTransport(api)) as c:
        yield c


class Sleeps:
    def __init__(self) -> None:
        self.calls: list[float] = []

    def __call__(self, seconds: float) -> None:
        self.calls.append(seconds)


def run(
    client: AgentPayClient,
    kinds: tuple[str, ...] | None = None,
    max_attempts: int = 4,
    *,
    retry_unknown: bool = False,
) -> tuple[Report, str, Sleeps]:
    out = io.StringIO()
    sleeps = Sleeps()
    planner = ServicePlanner(kinds) if kinds else ServicePlanner()
    report = ResearchAgent(
        client, planner, out, sleep=sleeps, max_attempts=max_attempts, retry_unknown=retry_unknown
    ).run("ETH")
    return report, out.getvalue(), sleeps


def short(kind: str) -> str:
    return kind.removeprefix("/paid/")


def by_kind(report: Report) -> dict[str, ItemResult]:
    return {short(i.kind): i for i in report.items}


# --- happy path --------------------------------------------------------------------------------------------


def test_default_trio_spends_22_cents(api: FakeAgentApi, client: AgentPayClient) -> None:
    report, text, sleeps = run(client)

    assert [(short(i.kind), i.status, i.charged) for i in report.items] == [
        ("news", SETTLED, 20_000),
        ("market-data", SETTLED, 50_000),
        ("sentiment", SETTLED, 150_000),
    ]
    assert report.spent == 220_000
    assert report.available == 780_000
    assert report.ok
    assert "Total spent: $0.22" in text
    assert "Remaining budget: $0.78" in text
    assert "/paid/market-data     $0.05  SETTLED" in text
    assert sleeps.calls == []


def test_each_item_has_its_own_key_ticker_and_max_amount(api: FakeAgentApi, client: AgentPayClient) -> None:
    run(client)

    keys = [r.headers["Idempotency-Key"] for r in api.purchases]
    assert len(set(keys)) == 3
    for r in api.purchases:
        body = json.loads(r.content)
        assert body["request"] == {"method": "GET", "path": "/", "query": {"ticker": "ETH"}}
        assert body["max_amount"] == str(PRICES[body["service_id"]])


# --- retries -----------------------------------------------------------------------------------------------


@pytest.mark.parametrize(
    ("first", "expected_sleep"),
    [
        (httpx.Response(429, json=problem(429, "rate_limited"), headers={"Retry-After": "2"}), 2.0),
        (httpx.Response(503, json=problem(503, "not_ready")), 0.25),
        (httpx.Response(409, json=problem(409, "request_in_progress"), headers={"Retry-After": "1"}), 1.0),
    ],
)
def test_nothing_stored_answer_is_retried_with_the_same_key(
    api: FakeAgentApi, client: AgentPayClient, first: httpx.Response, expected_sleep: float
) -> None:
    api.faults["news"] = lambda _req, attempt: first if attempt == 1 else None

    report, _, sleeps = run(client)

    attempts = api.attempts("news")
    assert len(attempts) == 2
    assert attempts[0].headers["Idempotency-Key"] == attempts[1].headers["Idempotency-Key"]
    assert attempts[0].content == attempts[1].content
    assert by_kind(report)["news"].status == SETTLED
    assert by_kind(report)["news"].attempts == 2
    assert sleeps.calls == [expected_sleep]
    assert report.spent == 220_000


def drop_first(req: httpx.Request, attempt: int) -> httpx.Response | None:
    if attempt == 1:
        raise httpx.ReadTimeout("lost", request=req)
    return None


def internal_first(_req: httpx.Request, attempt: int) -> httpx.Response | None:
    return httpx.Response(500, json=problem(500, "internal")) if attempt == 1 else None


@pytest.mark.parametrize("fault", [drop_first, internal_first], ids=["transport", "internal"])
def test_unknown_outcome_is_not_retried_by_default(
    api: FakeAgentApi, client: AgentPayClient, fault: Fault
) -> None:
    # The server does not store Idempotency-Key yet (M2): a retry could become a second payment.
    api.faults["market-data"] = fault

    report, text, sleeps = run(client)

    assert len(api.attempts("market-data")) == 1
    item = by_kind(report)["market-data"]
    assert (item.status, item.reason) in [(UNKNOWN, "outcome unknown"), (ERROR, "internal")]
    assert item.idempotency_key in text
    assert sleeps.calls == []
    assert not report.ok


def test_transport_give_up_is_reported_as_outcome_unknown(api: FakeAgentApi, client: AgentPayClient) -> None:
    def lost(req: httpx.Request, _n: int) -> httpx.Response:
        raise httpx.ReadTimeout("lost", request=req)

    api.faults["sentiment"] = lost

    report, text, _ = run(client, max_attempts=2, retry_unknown=True)

    sentiment = by_kind(report)["sentiment"]
    assert len(api.attempts("sentiment")) == 2
    assert sentiment.status == UNKNOWN
    assert sentiment.reason == "outcome unknown, gave up after 2 attempts"
    assert sentiment.charged == 0
    assert report.spent == 70_000
    assert report.pending == 150_000
    assert not report.ok
    line = "UNKNOWN (outcome unknown, gave up after 2 attempts) retry with Idempotency-Key"
    assert f"{line} {sentiment.idempotency_key}" in text
    assert "Pending (UNKNOWN, not spent, not released): $0.15" in text


@pytest.mark.parametrize("fault", [drop_first, internal_first], ids=["transport", "internal"])
def test_retry_unknown_retries_with_the_same_key(
    api: FakeAgentApi, client: AgentPayClient, fault: Fault
) -> None:
    api.faults["market-data"] = fault

    report, _, sleeps = run(client, retry_unknown=True)

    attempts = api.attempts("market-data")
    assert len(attempts) == 2
    assert len({r.headers["Idempotency-Key"] for r in attempts}) == 1
    assert attempts[0].content == attempts[1].content
    assert by_kind(report)["market-data"].status == SETTLED
    assert sleeps.calls == [0.25]


def test_retries_are_bounded_and_keep_the_key(api: FakeAgentApi, client: AgentPayClient) -> None:
    api.faults["news"] = lambda _req, _n: httpx.Response(503, json=problem(503, "not_ready"))

    report, text, sleeps = run(client, max_attempts=3)

    attempts = api.attempts("news")
    assert len(attempts) == 3
    assert len({r.headers["Idempotency-Key"] for r in attempts}) == 1
    news = by_kind(report)["news"]
    assert news.status == ERROR
    assert news.reason == "not_ready, gave up after 3 attempts"
    assert sleeps.calls == [0.25, 0.5]
    assert not report.ok
    assert f"retry with Idempotency-Key {news.idempotency_key}" in text
    # The other items still ran.
    assert report.spent == 200_000


# --- final denials -----------------------------------------------------------------------------------------


def test_demo_story_premium_report_is_denied_by_the_server() -> None:
    # docs/demo.md: $1.00 budget, $0.50 per-purchase max. The agent sends all four; the server refuses one.
    api = FakeAgentApi(available=1_000_000, per_tx_max=500_000)
    with AgentPayClient(BASE_URL, API_KEY, transport=httpx.MockTransport(api)) as demo:
        report, text, sleeps = run(demo, ("market-data", "news", "sentiment", "premium-report"))

    assert [(short(i.kind), i.status, i.reason) for i in report.items] == [
        ("news", SETTLED, None),
        ("market-data", SETTLED, None),
        ("sentiment", SETTLED, None),
        ("premium-report", DENIED, "per_tx_max"),
    ]
    assert len(api.attempts("premium-report")) == 1  # a final answer is never retried
    premium = by_kind(report)["premium-report"]
    assert (premium.charged, premium.payment_id) == (0, "pay-denied")
    assert report.spent == 220_000
    assert report.available == 780_000
    assert report.ok
    assert "/paid/premium-report     $0.80  DENIED (per_tx_max)" in text
    assert "Total spent: $0.22" in text
    assert sleeps.calls == []


@pytest.mark.parametrize(
    ("status", "code", "expected"),
    [
        (422, "price_exceeds_max", DENIED),
        (502, "upstream_failed", FAILED),
        (502, "payment_failed", FAILED),
        (409, "idempotency_conflict", ERROR),
    ],
)
def test_final_errors_stop_that_item_only(
    api: FakeAgentApi, client: AgentPayClient, status: int, code: str, expected: str
) -> None:
    api.faults["market-data"] = lambda _req, _n: httpx.Response(status, json=problem(status, code))

    report, text, _ = run(client)

    assert len(api.attempts("market-data")) == 1
    assert by_kind(report)["market-data"].status == expected
    assert by_kind(report)["market-data"].reason == code
    assert by_kind(report)["news"].status == SETTLED
    assert by_kind(report)["sentiment"].status == SETTLED
    assert f"{expected} ({code})" in text


def test_unknown_payment_is_reported_as_pending(api: FakeAgentApi, client: AgentPayClient) -> None:
    def unknown(req: httpx.Request, _n: int) -> httpx.Response:
        sid = json.loads(req.content)["service_id"]
        api.available -= PRICES[sid]  # the reservation stays (D-17)
        body = api._settled(sid, PRICES[sid], 99, state="UNKNOWN")
        del body["response"]
        return httpx.Response(202, json=body)

    api.faults["sentiment"] = unknown

    report, text, _ = run(client)

    assert by_kind(report)["sentiment"].status == UNKNOWN
    assert report.spent == 70_000
    assert report.pending == 150_000
    assert "Pending (UNKNOWN, not spent, not released): $0.15" in text


# --- budget ------------------------------------------------------------------------------------------------


def test_server_budget_answers_are_reported_item_by_item() -> None:
    # $0.06 left: the planner sends everything, the server's D-12 reservation decides each one.
    api = FakeAgentApi(available=60_000)
    with AgentPayClient(BASE_URL, API_KEY, transport=httpx.MockTransport(api)) as small:
        report, text, _ = run(small)

    assert len(api.purchases) == 3
    assert [(short(i.kind), i.status, i.reason) for i in report.items] == [
        ("news", SETTLED, None),
        ("market-data", DENIED, "insufficient_budget"),
        ("sentiment", DENIED, "insufficient_budget"),
    ]
    assert report.spent == 20_000
    assert report.available == 40_000
    assert report.ok
    assert "DENIED (insufficient_budget)" in text


def test_insufficient_budget_does_not_stop_cheaper_later_items(
    api: FakeAgentApi, client: AgentPayClient
) -> None:
    api.faults["news"] = lambda _req, _n: httpx.Response(422, json=problem(422, "insufficient_budget"))

    report, _, _ = run(client)

    assert len(api.purchases) == 3
    assert by_kind(report)["news"].status == DENIED
    assert by_kind(report)["market-data"].status == SETTLED
    assert by_kind(report)["sentiment"].status == SETTLED


def test_unknown_kind_is_reported(api: FakeAgentApi, client: AgentPayClient) -> None:
    report, text, _ = run(client, ("weather", "news"))

    assert [(short(i.kind), i.status, i.reason) for i in report.items] == [
        ("news", SETTLED, None),
        ("weather", SKIPPED, "not_in_catalog"),
    ]
    assert "weather" in text


def test_remaining_budget_is_marked_as_an_estimate_when_unreadable(api: FakeAgentApi) -> None:
    budget_reads = 0

    def handler(req: httpx.Request) -> httpx.Response:
        nonlocal budget_reads
        if req.url.path == "/v1/budget":
            budget_reads += 1
            if budget_reads > 1:
                return httpx.Response(503, json=problem(503, "not_ready"))
        return api(req)

    with AgentPayClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler)) as flaky:
        report, text, _ = run(flaky)

    assert report.available == 780_000  # from the last purchase's budget.available
    assert report.available_is_estimate
    assert "Remaining budget: $0.78 (estimate: the final budget read failed)" in text


# --- pure helpers ------------------------------------------------------------------------------------------


def test_report_formats_money_with_integer_helpers() -> None:
    report = Report(
        ticker="BTC",
        items=(ItemResult("news", SETTLED, price=20_000, charged=20_000),),
        available=1,
    )

    assert format_report(report) == (
        "Research report for BTC\n"
        "  news     $0.02  SETTLED\n"
        "Total spent: $0.02\n"
        "Remaining budget: $0.000001\n"
    )


def test_retry_delay_caps_retry_after() -> None:
    assert retry_delay(RateLimited("x", retry_after=3600), 1) == 30.0
    assert retry_delay(RateLimited("x"), 1) == 0.25
    assert retry_delay(RateLimited("x"), 3) == 1.0
    assert retry_delay(RateLimited("x"), 20) == 30.0


@pytest.mark.parametrize(
    ("err", "retry_unknown", "expected"),
    [
        (RateLimited("x", code="rate_limited"), False, True),
        (RequestInProgress("x", code="request_in_progress"), False, True),
        (ApiError("x", code="not_ready"), False, True),
        (ApiError("x", code="internal"), False, False),
        (ApiError("x", code="internal"), True, True),
        (TransportFailure("x"), False, False),
        (TransportFailure("x"), True, True),
        (ProtocolError("x"), True, False),
        (ApiError("x", code="insufficient_budget"), True, False),
        (PolicyDenied("x", code="policy_denied"), True, False),
    ],
)
def test_should_retry(err: AgentPayError, retry_unknown: bool, expected: bool) -> None:
    assert should_retry(err, retry_unknown=retry_unknown) is expected


def test_max_attempts_must_be_positive(client: AgentPayClient) -> None:
    with pytest.raises(ValueError, match="max_attempts"):
        ResearchAgent(client, ServicePlanner(), io.StringIO(), max_attempts=0)


# --- CLI ---------------------------------------------------------------------------------------------------


def cli(
    api: Callable[[httpx.Request], httpx.Response], argv: list[str], env: dict[str, str]
) -> tuple[int, str, str]:
    out, err = io.StringIO(), io.StringIO()
    code = main(argv, env=env, out=out, err=err, transport=httpx.MockTransport(api), sleep=lambda _s: None)
    return code, out.getvalue(), err.getvalue()


def test_cli_runs_the_default_trio(api: FakeAgentApi) -> None:
    code, out, err = cli(api, ["--ticker", "BTC"], {"AGENTPAY_API_KEY": API_KEY})

    assert code == 0
    assert "Research report for BTC" in out
    assert "Total spent: $0.22" in out
    assert err == ""
    assert all(r.url.host == "localhost" and r.url.port == 18080 for r in api.requests)
    assert all(r.headers["Authorization"] == f"Bearer {API_KEY}" for r in api.requests)


@pytest.mark.parametrize(("status", "problem_code"), [(404, "not_found"), (503, "not_ready")])
def test_cli_surfaces_initial_budget_errors(api: FakeAgentApi, status: int, problem_code: str) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/budget":
            return httpx.Response(status, json=problem(status, problem_code))
        return api(request)

    code, out, err = cli(handler, [], {"AGENTPAY_API_KEY": API_KEY})

    assert code == 1
    assert out == ""
    assert f"{status} {problem_code}" in err
    assert api.purchases == []


def test_cli_sandbox_planning_budget_is_only_an_estimate(api: FakeAgentApi) -> None:
    api.faults["news"] = drop_first
    api.per_tx_max = 100_000
    code, out, err = cli(api, ["--sandbox-planning-budget", "0"], {"AGENTPAY_API_KEY": API_KEY})

    assert code == 1  # the lost response is still an error
    assert err == ""
    assert all(r.url.path != "/v1/budget" for r in api.requests)
    assert len(api.purchases) == 3  # even with a zero planning amount
    assert "DENIED (per_tx_max)" in out
    assert "Total spent: $0.05" in out
    assert "Remaining sandbox planning budget: $-0.07 (estimate only)" in out


@pytest.mark.parametrize("value", ["-1", "1.00", "1000000000000000000"])
def test_cli_rejects_invalid_sandbox_planning_budget(api: FakeAgentApi, value: str) -> None:
    with pytest.raises(SystemExit, match=r"^2$"):
        cli(api, ["--sandbox-planning-budget", value], {"AGENTPAY_API_KEY": API_KEY})
    assert api.requests == []


def test_cli_retry_unknown_flag(api: FakeAgentApi) -> None:
    api.faults["news"] = drop_first
    env = {"AGENTPAY_API_KEY": API_KEY}

    assert cli(api, ["--base-url", BASE_URL], env)[0] == 1
    assert len(api.attempts("news")) == 1

    retried = FakeAgentApi()
    retried.faults["news"] = drop_first
    assert cli(retried, ["--base-url", BASE_URL, "--retry-unknown"], env)[0] == 0
    assert len(retried.attempts("news")) == 2


def test_cli_base_url_and_services(api: FakeAgentApi) -> None:
    code, out, _ = cli(
        api,
        ["--base-url", BASE_URL, "--services", "sentiment, /paid/news"],
        {"AGENTPAY_API_KEY": API_KEY, "AGENTPAY_BASE_URL": "http://ignored:1"},
    )

    assert code == 0
    assert [KEYS[json.loads(r.content)["service_id"]] for r in api.purchases] == ["news", "sentiment"]
    assert all(r.url.host == "agentpay.test" for r in api.requests)
    assert "Total spent: $0.17" in out


def test_cli_without_api_key_exits_2(api: FakeAgentApi) -> None:
    code, out, err = cli(api, [], {})

    assert code == 2
    assert "AGENTPAY_API_KEY" in err
    assert out == ""
    assert api.requests == []


def test_api_key_never_appears_in_output(api: FakeAgentApi) -> None:
    env = {"AGENTPAY_API_KEY": API_KEY}
    api.faults["news"] = lambda _req, _n: httpx.Response(503, json=problem(503, "not_ready"))
    outputs = [cli(api, ["--base-url", BASE_URL], env)]

    unauthorized = httpx.MockTransport(lambda _req: httpx.Response(401, json=problem(401, "unauthenticated")))
    out, err = io.StringIO(), io.StringIO()
    code = main(["--base-url", BASE_URL], env=env, out=out, err=err, transport=unauthorized)
    outputs.append((code, out.getvalue(), err.getvalue()))

    assert outputs[0][0] == 1  # news gave up
    assert code == 1
    assert "unauthenticated" in err.getvalue()
    for _code, stdout, stderr in outputs:
        assert API_KEY not in stdout + stderr
        assert "SECRET" not in stdout + stderr


# --- live smoke (compose stack) ----------------------------------------------------------------------------


@pytest.mark.integration
@pytest.mark.skipif(
    os.environ.get("AGENTPAY_INTEGRATION") != "1", reason="set AGENTPAY_INTEGRATION=1 (make up)"
)
def test_research_agent_smoke() -> None:
    """Buys the seeded trio through the local M1 mock stack with a sandbox planning estimate."""
    base_url = os.environ.get("AGENTPAY_BASE_URL", "http://localhost:18080")
    api_key = os.environ["AGENTPAY_API_KEY"]
    out = io.StringIO()
    with AgentPayClient(base_url, api_key) as live:
        report = ResearchAgent(live, ServicePlanner(), out, sandbox_planning_budget=1_000_000).run("ETH")

    assert report.ok
    assert [(short(i.kind), i.status) for i in report.items] == [
        ("news", SETTLED),
        ("market-data", SETTLED),
        ("sentiment", SETTLED),
    ]
    assert report.spent == 220_000
    assert report.available_is_estimate
    assert "Remaining sandbox planning budget: $0.78 (estimate only)" in out.getvalue()
    assert api_key not in out.getvalue()
