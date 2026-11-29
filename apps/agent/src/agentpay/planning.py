"""Planning rules for the research agent: which catalog services to buy, in which order.

Pure functions over frozen values (coding-standards §3): no I/O, no clock, money as ``int`` atomic units
(D-08). Services are matched by their catalog key, the full gateway path (``/paid/market-data``), never by
price or display name, so a repriced or renamed service is still found.
"""

from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from urllib.parse import urlsplit

from agentpay.models import Service

GATEWAY_PREFIX = "/paid/"
DEFAULT_KINDS: tuple[str, ...] = ("/paid/market-data", "/paid/news", "/paid/sentiment")
"""The scripted research run of docs/demo.md: $0.05 + $0.02 + $0.15 = $0.22."""

NOT_IN_CATALOG = "not_in_catalog"


@dataclass(frozen=True, slots=True)
class Skipped:
    """A wanted kind the plan leaves out, with a reason code (``not_in_catalog``)."""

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
    """A service's stable catalog key: the path of its gateway URL (``/paid/news``)."""
    return _normal_path(urlsplit(service.gateway_url).path)


def catalog_key(name: str) -> str:
    """A wanted kind as a catalog key: a path is kept, a short name ``news`` becomes ``/paid/news``."""
    name = name.strip()
    if not name:
        raise ValueError("a service name must not be empty")
    return _normal_path(name if name.startswith("/") else GATEWAY_PREFIX + name)


def _normal_path(path: str) -> str:
    return "/" + path.strip("/")


def plan_purchases(catalog: Iterable[Service], wanted_kinds: Sequence[str]) -> Plan:
    """Resolve each wanted catalog key to a service; buy order is cheapest first.

    The planner does not judge the budget or the policy: the server does, per purchase (D-12, D-22), and the
    agent reports each answer. Deterministic: the same inputs give the same plan. A repeated key is bought
    once; a key the catalog does not have is reported as ``not_in_catalog``.
    """
    by_key: dict[str, Service] = {}
    for service in sorted(catalog, key=lambda s: s.id):  # first id wins if two services share a key
        by_key.setdefault(service_key(service), service)

    chosen: list[Service] = []
    skipped: list[Skipped] = []
    for kind in dict.fromkeys(wanted_kinds):
        service = by_key.get(kind)
        if service is None:
            skipped.append(Skipped(kind, NOT_IN_CATALOG))
        else:
            chosen.append(service)
    chosen.sort(key=lambda s: (s.price, s.id))
    return Plan(chosen=tuple(chosen), skipped=tuple(skipped))


def choose_services(catalog: Iterable[Service], wanted_kinds: Sequence[str]) -> list[Service]:
    """The services to buy, cheapest first; see :func:`plan_purchases`."""
    return list(plan_purchases(catalog, wanted_kinds).chosen)


class ServicePlanner:
    """Holds the kinds an agent wants; each :meth:`plan` call is the pure rule above."""

    def __init__(self, wanted_kinds: Sequence[str] = DEFAULT_KINDS) -> None:
        if not wanted_kinds or any(not k.strip() for k in wanted_kinds):
            raise ValueError("wanted_kinds must be non-empty names")
        self.wanted_kinds = tuple(catalog_key(k) for k in wanted_kinds)

    def plan(self, catalog: Iterable[Service]) -> Plan:
        return plan_purchases(catalog, self.wanted_kinds)
