"""Table tests for the pure planning rules."""

import dataclasses

import pytest

from agentpay import Service
from agentpay.planning import (
    DEFAULT_KINDS,
    NOT_IN_CATALOG,
    OVER_BUDGET,
    BudgetPlanner,
    Skipped,
    choose_services,
    plan_purchases,
    service_key,
)
from catalog import CATALOG, service_json


@pytest.mark.parametrize(
    ("budget", "wanted", "chosen", "skipped"),
    [
        # The demo story: $1.00 buys the default trio ($0.22).
        (1_000_000, DEFAULT_KINDS, ["market-data", "news", "sentiment"], []),
        # Exactly enough is enough.
        (220_000, DEFAULT_KINDS, ["market-data", "news", "sentiment"], []),
        # One unit short: sentiment no longer fits, the cheaper ones still do.
        (219_999, DEFAULT_KINDS, ["market-data", "news"], [("sentiment", OVER_BUDGET)]),
        # A kind that does not fit is skipped and the walk goes on to cheaper kinds.
        (
            60_000,
            ["sentiment", "market-data", "news"],
            ["market-data"],
            [("sentiment", OVER_BUDGET), ("news", OVER_BUDGET)],
        ),
        (70_000, ["sentiment", "market-data", "news"], ["market-data", "news"], [("sentiment", OVER_BUDGET)]),
        # Nothing left, nothing bought.
        (0, DEFAULT_KINDS, [], [(k, OVER_BUDGET) for k in DEFAULT_KINDS]),
        (-5, ["news"], [], [("news", OVER_BUDGET)]),
        # Unknown kinds are reported, not guessed.
        (1_000_000, ["news", "weather"], ["news"], [("weather", NOT_IN_CATALOG)]),
        # Wanted order wins, and a repeated kind is bought once.
        (1_000_000, ["sentiment", "news", "sentiment"], ["sentiment", "news"], []),
        # Premium fits a $1.00 budget; the per-purchase max is the server's call (D-22), not the planner's.
        (1_000_000, ["premium-report", "sentiment"], ["premium-report", "sentiment"], []),
        (1_000_000, [], [], []),
    ],
)
def test_plan_purchases(
    budget: int, wanted: list[str], chosen: list[str], skipped: list[tuple[str, str]]
) -> None:
    plan = plan_purchases(CATALOG, budget, wanted)

    assert [service_key(s) for s in plan.chosen] == chosen
    assert plan.skipped == tuple(Skipped(k, r) for k, r in skipped)
    assert plan.total <= max(budget, 0)
    assert choose_services(CATALOG, budget, wanted) == list(plan.chosen)


def test_matches_by_key_not_price_or_name() -> None:
    repriced = Service.from_json(service_json("news", "30000"))
    renamed = dataclasses.replace(repriced, name="Headlines v2")

    chosen = choose_services([renamed], 1_000_000, ["news"])

    assert chosen == [renamed]
    assert chosen[0].price == 30_000


def test_is_deterministic_regardless_of_catalog_order() -> None:
    forward = choose_services(CATALOG, 1_000_000, DEFAULT_KINDS)
    backward = choose_services(list(reversed(CATALOG)), 1_000_000, DEFAULT_KINDS)

    assert forward == backward


def test_duplicate_key_picks_lowest_id() -> None:
    a = Service.from_json(service_json("news"))
    b = dataclasses.replace(a, id="0000-first", price=99_000)

    assert choose_services([a, b], 1_000_000, ["news"]) == [b]


@pytest.mark.parametrize(
    ("url", "expected"),
    [
        ("http://localhost:8081/paid/market-data", "market-data"),
        ("http://localhost:8081/paid/news/", "news"),
        ("http://gw.example/paid/sentiment?x=1", "sentiment"),
        ("http://gw.example/", ""),
    ],
)
def test_service_key(url: str, expected: str) -> None:
    svc = dataclasses.replace(CATALOG[0], gateway_url=url)

    assert service_key(svc) == expected


@pytest.mark.parametrize("bad", [0.22, True, "220000"])
def test_budget_must_be_int_units(bad: object) -> None:
    with pytest.raises(TypeError):
        plan_purchases(CATALOG, bad, DEFAULT_KINDS)  # type: ignore[arg-type]


def test_budget_planner_uses_its_kinds() -> None:
    planner = BudgetPlanner(["news"])

    assert [service_key(s) for s in planner.plan(CATALOG, 1_000_000).chosen] == ["news"]
    assert BudgetPlanner().wanted_kinds == DEFAULT_KINDS


@pytest.mark.parametrize("bad", [[], [""]])
def test_budget_planner_rejects_empty_kinds(bad: list[str]) -> None:
    with pytest.raises(ValueError, match="wanted_kinds"):
        BudgetPlanner(bad)
