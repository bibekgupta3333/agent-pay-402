"""Table tests for the pure planning rules."""

import dataclasses

import pytest

from agentpay import Service
from agentpay.planning import (
    DEFAULT_KINDS,
    NOT_IN_CATALOG,
    ServicePlanner,
    Skipped,
    catalog_key,
    choose_services,
    plan_purchases,
    service_key,
)
from catalog import CATALOG, service_json


def paths(*names: str) -> list[str]:
    return [f"/paid/{n}" for n in names]


@pytest.mark.parametrize(
    ("wanted", "chosen", "skipped"),
    [
        # The demo trio, cheapest first: $0.02 + $0.05 + $0.15.
        (DEFAULT_KINDS, paths("news", "market-data", "sentiment"), []),
        # The premium report is planned too: the server, not the planner, refuses it (D-22).
        (
            paths("premium-report", "sentiment", "news", "market-data"),
            paths("news", "market-data", "sentiment", "premium-report"),
            [],
        ),
        # Unknown keys are reported, not guessed; a bare name is not a catalog key.
        (paths("news", "weather"), paths("news"), [("/paid/weather", NOT_IN_CATALOG)]),
        (["news"], [], [("news", NOT_IN_CATALOG)]),
        # A repeated key is bought once.
        (paths("sentiment", "news", "sentiment"), paths("news", "sentiment"), []),
        ([], [], []),
    ],
)
def test_plan_purchases(wanted: list[str], chosen: list[str], skipped: list[tuple[str, str]]) -> None:
    plan = plan_purchases(CATALOG, wanted)

    assert [service_key(s) for s in plan.chosen] == chosen
    assert plan.skipped == tuple(Skipped(k, r) for k, r in skipped)
    assert choose_services(CATALOG, wanted) == list(plan.chosen)


def test_default_trio_totals_22_cents() -> None:
    assert plan_purchases(CATALOG, DEFAULT_KINDS).total == 220_000


def test_matches_by_key_not_price_or_name() -> None:
    repriced = Service.from_json(service_json("news", "30000"))
    renamed = dataclasses.replace(repriced, name="Headlines v2")

    chosen = choose_services([renamed], ["/paid/news"])

    assert chosen == [renamed]
    assert chosen[0].price == 30_000


def test_matches_the_full_path_not_the_last_segment() -> None:
    other = dataclasses.replace(CATALOG[2], id="x", gateway_url="http://localhost:8081/free/news")

    assert choose_services([other], ["/paid/news"]) == []


def test_is_deterministic_regardless_of_catalog_order() -> None:
    wanted = paths("premium-report", "news", "fundamentals", "market-data", "sentiment")

    assert choose_services(CATALOG, wanted) == choose_services(list(reversed(CATALOG)), wanted)


def test_equal_prices_order_by_id() -> None:
    a = dataclasses.replace(CATALOG[2], id="b-id", gateway_url="http://gw/paid/a")
    b = dataclasses.replace(CATALOG[2], id="a-id", gateway_url="http://gw/paid/b")

    assert choose_services([a, b], paths("a", "b")) == [b, a]


def test_duplicate_key_picks_lowest_id() -> None:
    a = Service.from_json(service_json("news"))
    b = dataclasses.replace(a, id="0000-first", price=99_000)

    assert choose_services([a, b], ["/paid/news"]) == [b]


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("http://localhost:8081/paid/market-data", "/paid/market-data"),
        ("http://localhost:8081/paid/news/", "/paid/news"),
        ("http://gw.example/paid/sentiment?x=1", "/paid/sentiment"),
        ("http://gw.example/", "/"),
    ],
)
def test_service_key(url: str, expected: str) -> None:
    svc = dataclasses.replace(CATALOG[0], gateway_url=url)

    assert service_key(svc) == expected


@pytest.mark.parametrize(
    ("name", "expected"),
    [
        ("news", "/paid/news"),
        (" market-data ", "/paid/market-data"),
        ("/paid/news", "/paid/news"),
        ("/paid/news/", "/paid/news"),
        ("/other/thing", "/other/thing"),
    ],
)
def test_catalog_key(name: str, expected: str) -> None:
    assert catalog_key(name) == expected


def test_service_planner_normalizes_its_kinds() -> None:
    planner = ServicePlanner(["news", "/paid/sentiment"])

    assert planner.wanted_kinds == ("/paid/news", "/paid/sentiment")
    assert [service_key(s) for s in planner.plan(CATALOG).chosen] == paths("news", "sentiment")
    assert ServicePlanner().wanted_kinds == DEFAULT_KINDS


@pytest.mark.parametrize("bad", [[], [""], [" "]])
def test_service_planner_rejects_empty_kinds(bad: list[str]) -> None:
    with pytest.raises(ValueError, match="wanted_kinds"):
        ServicePlanner(bad)
