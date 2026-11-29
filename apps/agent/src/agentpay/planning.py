"""Planning rules for the research agent: which catalog services to buy within a budget.

Pure functions over frozen values (coding-standards §3): no I/O, no clock, money as ``int`` atomic units
(D-08). Services are matched by their catalog key (the last segment of ``gateway_url``, e.g. ``market-data``),
never by price or display name, so a repriced or renamed service is still found.
"""

from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from urllib.parse import urlsplit

from agentpay.models import Service

DEFAULT_KINDS: tuple[str, ...] = ("market-data", "news", "sentiment")
"""The scripted research run of docs/demo.md: $0.05 + $0.02 + $0.15 = $0.22."""

NOT_IN_CATALOG = "not_in_catalog"
OVER_BUDGET = "over_budget"


@dataclass(frozen=True, slots=True)
class Skipped:
    """A wanted kind the plan leaves out, with a reason code (``not_in_catalog`` or ``over_budget``)."""

    kind: str
    reason: str


@dataclass(frozen=True, slots=True)
class Plan:
    chosen: tuple[Service, ...]
    skipped: tuple[Skipped, ...]

    @property
    def total(self) -> int:
        return sum(s.price for s in self.chosen)


def service_key(service: Service) -> str:
    """A service's stable catalog key: the last gateway URL path segment (``/paid/news`` is ``news``)."""
    segments = [s for s in urlsplit(service.gateway_url).path.split("/") if s]
    return segments[-1] if segments else ""


def plan_purchases(catalog: Iterable[Service], budget_units: int, wanted_kinds: Sequence[str]) -> Plan:
    """Walk ``wanted_kinds`` in order and keep each service whose price still fits the remaining budget.

    Deterministic: the same inputs give the same plan. Repeated kinds are bought once. A kind that does not
    fit is skipped and the walk goes on, so a cheaper later kind can still be bought.
    """
    if not isinstance(budget_units, int) or isinstance(budget_units, bool):
        raise TypeError(f"budget must be int atomic units, got {type(budget_units).__name__}")
    by_key: dict[str, Service] = {}
    for service in sorted(catalog, key=lambda s: s.id):  # first id wins if two services share a key
        by_key.setdefault(service_key(service), service)

    remaining = max(budget_units, 0)
    chosen: list[Service] = []
    skipped: list[Skipped] = []
    for kind in dict.fromkeys(wanted_kinds):
        service = by_key.get(kind)
        if service is None:
            skipped.append(Skipped(kind, NOT_IN_CATALOG))
        elif service.price > remaining:
            skipped.append(Skipped(kind, OVER_BUDGET))
        else:
            chosen.append(service)
            remaining -= service.price
    return Plan(chosen=tuple(chosen), skipped=tuple(skipped))


def choose_services(
    catalog: Iterable[Service], budget_units: int, wanted_kinds: Sequence[str]
) -> list[Service]:
    """The services to buy, in ``wanted_kinds`` order; see :func:`plan_purchases`."""
    return list(plan_purchases(catalog, budget_units, wanted_kinds).chosen)


class BudgetPlanner:
    """Holds the kinds an agent wants; each :meth:`plan` call is the pure rule above."""

    def __init__(self, wanted_kinds: Sequence[str] = DEFAULT_KINDS) -> None:
        kinds = tuple(wanted_kinds)
        if not kinds or any(not k for k in kinds):
            raise ValueError("wanted_kinds must be non-empty keys")
        self.wanted_kinds = kinds

    def plan(self, catalog: Iterable[Service], budget_units: int) -> Plan:
        return plan_purchases(catalog, budget_units, self.wanted_kinds)
