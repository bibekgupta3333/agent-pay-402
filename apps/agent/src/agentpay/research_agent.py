"""Scripted research agent: buys market data, news and sentiment for a ticker, then prints a short report.

Run it with ``python -m agentpay.research_agent --ticker ETH``. The API key is read
from ``AGENTPAY_API_KEY`` and never printed (D-20). Money is ``int`` atomic units, formatted only for display
(D-08). Every requested item is sent and the server decides budget and policy (D-12, D-22). Each item has its
own ``Idempotency-Key``, reused on every retry (D-15); see :func:`should_retry` for what is retried. Final
answers (denials, failures) are reported, never retried.
"""

import argparse
import os
import sys
import time
import uuid
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass
from typing import Any, Protocol, TextIO

import httpx

from agentpay.client import AgentPayClient
from agentpay.errors import AgentPayError, PolicyDenied, TransportFailure
from agentpay.models import Budget, Purchase, Service
from agentpay.money import format_units, format_usdc, parse_units
from agentpay.planning import DEFAULT_KINDS, Plan, ServicePlanner, service_key

DEFAULT_BASE_URL = "http://localhost:18080"
DEFAULT_MAX_ATTEMPTS = 4
MAX_RETRY_DELAY = 30.0  # seconds; caps a server's Retry-After so a demo never hangs

# Item outcomes. SETTLED and UNKNOWN are payment states (D-13); the rest describe what the agent did.
SETTLED = "SETTLED"
UNKNOWN = "UNKNOWN"  # 202: the budget stays reserved until the reconciler decides (D-17)
DENIED = "DENIED"  # 422 insufficient_budget / policy_denied / price_exceeds_max
FAILED = "FAILED"  # 502 upstream_failed / payment_failed; the reservation was released
SKIPPED = "SKIPPED"  # never sent (not in the catalog)
OUTCOME_UNKNOWN = "outcome unknown"  # reason for a lost response: maybe paid, maybe not (D-17)
ERROR = "ERROR"  # anything else, including retries running out; the key is kept for a later retry

# Answers where the server stored nothing, so a retry with the same key is safe even before the server honours
# Idempotency-Key: 429 is returned before idempotency runs, 409 request_in_progress means the first request
# still runs, and 503 not_ready means the request was never accepted.
NOTHING_STORED_CODES = frozenset({"rate_limited", "request_in_progress", "not_ready"})
_DENIAL_CODES = frozenset({"insufficient_budget", "policy_denied", "price_exceeds_max"})
_FAILURE_CODES = frozenset({"upstream_failed", "payment_failed"})


class PurchaseApi(Protocol):
    """The slice of :class:`AgentPayClient` the agent uses (so tests can swap it)."""

    def list_services(self) -> list[Service]: ...
    def get_budget(self) -> Budget: ...
    def purchase(
        self,
        service_id: str,
        request: Mapping[str, Any] | None = None,
        idempotency_key: str | None = None,
        *,
        max_amount: int | None = None,
    ) -> Purchase: ...


class Planner(Protocol):
    wanted_kinds: tuple[str, ...]

    def plan(self, catalog: Sequence[Service]) -> Plan: ...


@dataclass(frozen=True, slots=True)
class ItemResult:
    """What happened to one wanted kind. ``price`` is the catalog price; ``charged`` the settled amount."""

    kind: str
    status: str
    price: int = 0
    charged: int = 0
    reason: str | None = None
    attempts: int = 0
    idempotency_key: str | None = None
    payment_id: str | None = None


@dataclass(frozen=True, slots=True)
class Report:
    ticker: str
    items: tuple[ItemResult, ...]
    available: int  # budget left after the run, reported by the server or estimated
    available_is_estimate: bool = False
    sandbox_budget: bool = False

    @property
    def spent(self) -> int:
        return sum(i.charged for i in self.items if i.status == SETTLED)

    @property
    def pending(self) -> int:
        """``UNKNOWN`` items at their catalog price: a 202 still reserved, or a lost response (D-17)."""
        return sum(i.price for i in self.items if i.status == UNKNOWN)

    @property
    def ok(self) -> bool:
        """False when an item ended in ``ERROR`` or with an unknown outcome; denials and skips are clean."""
        return all(i.status != ERROR and not _outcome_unknown(i) for i in self.items)


# --- pure rules ---------------------------------------------------------------------------------------------


def retry_delay(err: AgentPayError, attempt: int) -> float:
    """Seconds to wait before retry ``attempt + 1``: the server's ``Retry-After``, else 0.25 s doubling."""
    if err.retry_after is not None:
        return min(float(err.retry_after), MAX_RETRY_DELAY)
    return min(0.25 * 2 ** (attempt - 1), MAX_RETRY_DELAY)


def should_retry(err: AgentPayError, *, retry_unknown: bool) -> bool:
    """The agent's retry policy, narrower than the library's ``retryable`` flag.

    Always retried: answers where nothing was stored (``NOTHING_STORED_CODES``). A lost response
    (``TransportFailure``) or a 500 ``internal`` may have created a payment; retrying it is safe only once the
    server stores idempotency keys and replays the first payment (D-15). Until then the agent leaves it alone
    unless ``retry_unknown`` is set. TODO: default ``retry_unknown`` to True once the idempotency store lands.
    """
    if not err.retryable:
        return False
    return err.code in NOTHING_STORED_CODES or retry_unknown


def outcome_of(err: AgentPayError) -> tuple[str, str]:
    """Map a final error to ``(status, reason)``. Switches on ``code`` only (api-design §1.7)."""
    if isinstance(err, TransportFailure):
        # No response: the payment may exist. Never report it as failed or charged 0 (D-17); it stays pending.
        return UNKNOWN, OUTCOME_UNKNOWN
    code = err.code or type(err).__name__
    if isinstance(err, PolicyDenied) and err.reason:
        return DENIED, err.reason  # per_tx_max, daily_limit, agent_paused (D-22)
    if code in _DENIAL_CODES:
        return DENIED, code
    if code in _FAILURE_CODES:
        return FAILED, code
    return ERROR, code


def _outcome_unknown(item: ItemResult) -> bool:
    return item.reason is not None and item.reason.startswith(OUTCOME_UNKNOWN)


def format_report(report: Report) -> str:
    """The printed report: one line per item, then totals. Integer money helpers only (D-08)."""
    width = max([len(i.kind) for i in report.items] + [4])
    lines = [f"Research report for {report.ticker}"]
    for item in report.items:
        price = f"${format_usdc(item.price)}" if item.price else "-"
        status = item.status + (f" ({item.reason})" if item.reason else "")
        if (item.status == ERROR or _outcome_unknown(item)) and item.idempotency_key:
            status += f" retry with Idempotency-Key {item.idempotency_key}"
        lines.append(f"  {item.kind:<{width}}  {price:>8}  {status}")
    lines.append(f"Total spent: ${format_usdc(report.spent)}")
    if report.pending:
        lines.append(f"Pending (UNKNOWN, not spent, not released): ${format_usdc(report.pending)}")
    if report.sandbox_budget:
        lines.append(f"Remaining sandbox planning budget: ${format_usdc(report.available)} (estimate only)")
    else:
        estimate = " (estimate: the final budget read failed)" if report.available_is_estimate else ""
        lines.append(f"Remaining budget: ${format_usdc(report.available)}{estimate}")
    return "\n".join(lines) + "\n"


# --- agent --------------------------------------------------------------------------------------------------


class ResearchAgent:
    """Buys every planned item cheapest first, retrying per :func:`should_retry` with the same key, reports
    each server answer (settled, denied, failed) and writes the report to ``out``.

    ``sandbox_planning_budget`` is a starting amount in atomic USDC units for the M1 mock stack.
    It replaces budget reads with a report estimate and does not limit purchases.
    """

    def __init__(
        self,
        client: PurchaseApi,
        planner: Planner,
        out: TextIO,
        *,
        max_attempts: int = DEFAULT_MAX_ATTEMPTS,
        sleep: Callable[[float], None] = time.sleep,
        new_key: Callable[[], str] = lambda: str(uuid.uuid4()),
        retry_unknown: bool = False,
        sandbox_planning_budget: int | None = None,
    ) -> None:
        if max_attempts < 1:
            raise ValueError("max_attempts must be at least 1")
        if sandbox_planning_budget is not None:
            format_units(sandbox_planning_budget)
            if sandbox_planning_budget < 0:
                raise ValueError("sandbox_planning_budget must be non-negative")
        self._client = client
        self._planner = planner
        self._out = out
        self._max_attempts = max_attempts
        self._sleep = sleep
        self._new_key = new_key
        self._retry_unknown = retry_unknown
        self._sandbox_planning_budget = sandbox_planning_budget

    def run(self, ticker: str) -> Report:
        catalog = self._client.list_services()
        remaining = self._sandbox_planning_budget
        sandbox_budget = remaining is not None
        if remaining is None:
            remaining = self._client.get_budget().available
        plan = self._planner.plan(catalog)

        # Every planned item is sent: the server decides budget (D-12) and policy (D-22), and each answer is
        # reported. Pre-judging here would hide exactly the denials the demo exists to show (D-51).
        items: list[ItemResult] = []
        for service in plan.chosen:
            result, available = self._buy(service_key(service), service, ticker)
            items.append(result)
            if sandbox_budget:
                remaining -= result.price if result.status == UNKNOWN else result.charged
            elif result.status in (SETTLED, UNKNOWN):
                remaining = available if available is not None else remaining - service.price
        items.extend(ItemResult(s.kind, SKIPPED, reason=s.reason) for s in plan.skipped)

        available, estimated = (remaining, True) if sandbox_budget else self._final_available(remaining)
        report = Report(
            ticker, tuple(items), available, available_is_estimate=estimated, sandbox_budget=sandbox_budget
        )
        self._out.write(format_report(report))
        return report

    def _buy(self, kind: str, service: Service, ticker: str) -> tuple[ItemResult, int | None]:
        key = self._new_key()  # one key per item, reused on every retry (D-15)
        request = {"method": "GET", "path": "/", "query": {"ticker": ticker}}
        for attempt in range(1, self._max_attempts + 1):
            try:
                # max_amount = catalog price: a seller quoting more is refused, not paid (price_exceeds_max).
                purchase = self._client.purchase(service.id, request, key, max_amount=service.price)
            except AgentPayError as err:
                retry = should_retry(err, retry_unknown=self._retry_unknown)
                if retry and attempt < self._max_attempts:
                    self._sleep(retry_delay(err, attempt))
                    continue
                status, reason = outcome_of(err)
                if retry:
                    reason = f"{reason}, gave up after {attempt} attempts"
                item = ItemResult(kind, status, service.price, 0, reason, attempt, key, err.payment_id)
                return item, None
            payment = purchase.payment
            charged = payment.amount if payment.state == SETTLED else 0
            item = ItemResult(kind, payment.state, service.price, charged, None, attempt, key, payment.id)
            return item, purchase.available
        raise AssertionError("unreachable")  # pragma: no cover

    def _final_available(self, fallback: int) -> tuple[int, bool]:
        """The server's ``available`` after the run, or ``(fallback, True)`` when it cannot be read."""
        try:
            return self._client.get_budget().available, False
        except AgentPayError:
            return fallback, True


# --- CLI ----------------------------------------------------------------------------------------------------


def _parse_args(argv: Sequence[str] | None, env: Mapping[str, str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(
        prog="python -m agentpay.research_agent",
        description="Buy research data for a ticker through AgentPay and print what it cost. "
        "The API key is read from AGENTPAY_API_KEY.",
    )
    parser.add_argument(
        "--base-url",
        default=env.get("AGENTPAY_BASE_URL", DEFAULT_BASE_URL),
        help=f"agent API base URL (default: $AGENTPAY_BASE_URL or {DEFAULT_BASE_URL})",
    )
    parser.add_argument("--ticker", default="ETH", help="ticker to research (default: ETH)")
    parser.add_argument(
        "--services",
        default=",".join(DEFAULT_KINDS),
        help="comma-separated gateway paths to buy; a short name means /paid/<name> "
        f"(default: {','.join(DEFAULT_KINDS)})",
    )
    parser.add_argument(
        "--sandbox-planning-budget",
        type=parse_units,
        metavar="ATOMIC_USDC",
        help="starting amount in atomic USDC units (1000000 = $1.00) for the M1 mock stack; "
        "replaces budget reads with a report estimate only and does not limit purchases",
    )
    parser.add_argument(
        "--retry-unknown",
        action="store_true",
        help="also retry lost responses and 500 internal with the same key (off: safe only once the server "
        "stores idempotency keys)",
    )
    args = parser.parse_args(argv)
    if args.sandbox_planning_budget is not None and args.sandbox_planning_budget < 0:
        parser.error("--sandbox-planning-budget must be non-negative")
    return args


def main(
    argv: Sequence[str] | None = None,
    *,
    env: Mapping[str, str] | None = None,
    out: TextIO | None = None,
    err: TextIO | None = None,
    transport: httpx.BaseTransport | None = None,
    sleep: Callable[[float], None] = time.sleep,
) -> int:
    """Exit codes: 0 done (denials included), 1 an item or the run errored, 2 bad usage or no API key."""
    env = os.environ if env is None else env
    out = sys.stdout if out is None else out
    err = sys.stderr if err is None else err
    args = _parse_args(argv, env)
    api_key = env.get("AGENTPAY_API_KEY", "")
    if not api_key:
        err.write("AGENTPAY_API_KEY is not set (create an agent key first; see docs/demo.md)\n")
        return 2
    kinds = [k.strip() for k in args.services.split(",") if k.strip()]
    if not kinds:
        err.write("--services needs at least one catalog key\n")
        return 2
    try:
        with AgentPayClient(args.base_url, api_key, transport=transport) as client:
            planner = ServicePlanner(kinds)
            agent = ResearchAgent(
                client,
                planner,
                out,
                sleep=sleep,
                retry_unknown=args.retry_unknown,
                sandbox_planning_budget=args.sandbox_planning_budget,
            )
            report = agent.run(args.ticker)
    except (AgentPayError, ValueError) as failure:
        # Messages carry the server's code and detail, never the key (D-20).
        err.write(f"research agent failed: {failure}\n")
        return 1
    return 0 if report.ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
