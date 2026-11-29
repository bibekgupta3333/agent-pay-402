"""Exceptions raised by :class:`agentpay.AgentPayClient`.

Every exception carries the ``idempotency_key`` that was sent (purchases only), so a caller can always retry
with the same key after any failure, including a timeout, and never pay twice (D-15).
"""

from collections.abc import Mapping
from typing import Any

import httpx

PROBLEM_CONTENT_TYPE = "application/problem+json"


class AgentPayError(Exception):
    """Base class for every error the client raises."""

    def __init__(
        self,
        message: str,
        *,
        status: int | None = None,
        code: str | None = None,
        title: str | None = None,
        detail: str | None = None,
        request_id: str | None = None,
        payment_id: str | None = None,
        idempotency_key: str | None = None,
        problem: Mapping[str, Any] | None = None,
        retry_after: int | None = None,
    ) -> None:
        super().__init__(message)
        self.status = status
        self.code = code
        self.title = title
        self.detail = detail
        self.request_id = request_id
        self.payment_id = payment_id
        self.idempotency_key = idempotency_key
        self.problem: Mapping[str, Any] = problem or {}
        self.retry_after = retry_after  # Retry-After in seconds, when the server sent one

    @property
    def retryable(self) -> bool:
        """True when retrying with the same ``idempotency_key`` may succeed. False unless a subclass knows
        better, so a caller that retries only on ``retryable`` never retries a final answer."""
        return False


# Codes where the same request may succeed later. Retry with the same Idempotency-Key, never a new one: a new
# key would be a new payment (D-15). Every other code (denials, conflicts, upstream_failed,
# payment_failed, ...) is final for its key.
RETRYABLE_CODES = frozenset({"not_ready", "internal", "request_in_progress", "rate_limited"})


class ApiError(AgentPayError):
    """A non-2xx response; also the fallback for problem codes without a dedicated class."""

    @property
    def retryable(self) -> bool:
        """True when retrying with the same ``idempotency_key`` may succeed (derived from ``code`` only)."""
        return self.code in RETRYABLE_CODES


class InsufficientBudget(ApiError):
    """``422 insufficient_budget``: the D-12 reservation found too little budget. Final for the key."""


class PolicyDenied(ApiError):
    """``422 policy_denied``: ``reason`` is ``agent_paused``, ``per_tx_max`` or ``daily_limit`` (D-22)."""

    @property
    def reason(self) -> str | None:
        reason = self.problem.get("reason")
        return reason if isinstance(reason, str) else None


class PriceExceedsMax(ApiError):
    """``422 price_exceeds_max``: the seller quoted more than ``max_amount``. Final for the key."""


class IdempotencyConflict(ApiError):
    """``409 idempotency_conflict``: the key was already used with a different request body (D-15)."""


class RequestInProgress(ApiError):
    """``409 request_in_progress``: the first request with this key still holds its lease. Retry with the same
    key after ``retry_after`` seconds (D-15)."""


class RateLimited(ApiError):
    """``429 rate_limited``: nothing was stored, so a retry with the same key after ``retry_after`` is safe
    (D-42)."""


class NotFound(ApiError):
    """``404 not_found``: unknown ID, or one that belongs to another agent."""


class Unauthorized(ApiError):
    """``401 unauthenticated`` (missing, unknown or revoked key) or ``403 forbidden`` (wrong kind of key)."""


# Clients switch on ``code``, never on status, title or detail (api-design §1.7).
_BY_CODE: dict[str, type[ApiError]] = {
    "insufficient_budget": InsufficientBudget,
    "policy_denied": PolicyDenied,
    "price_exceeds_max": PriceExceedsMax,
    "idempotency_conflict": IdempotencyConflict,
    "request_in_progress": RequestInProgress,
    "rate_limited": RateLimited,
    "not_found": NotFound,
    "unauthenticated": Unauthorized,
    "forbidden": Unauthorized,
}


class TransportFailure(AgentPayError):
    """The request never got an HTTP response (connect error, timeout, ...). The outcome is unknown:
    retry a purchase with the same ``idempotency_key`` (D-15, D-17)."""

    @property
    def retryable(self) -> bool:
        # The same key returns the first payment if one was created, so asking again is always safe (D-15).
        return True


class ProtocolError(AgentPayError):
    """A 2xx response whose body breaks the API contract (bad JSON, missing field, bad money string)."""


def error_from_response(response: httpx.Response, *, idempotency_key: str | None = None) -> AgentPayError:
    """Build the exception for a non-2xx response (pure apart from reading the response)."""
    problem = _problem_body(response)
    code = _opt_str(problem.get("code"))
    title = _opt_str(problem.get("title"))
    detail = _opt_str(problem.get("detail"))
    message = f"{response.status_code} {code or 'error'}: {detail or title or response.reason_phrase}"
    cls = _BY_CODE.get(code or "", ApiError)
    return cls(
        message,
        status=response.status_code,
        code=code,
        title=title,
        detail=detail,
        request_id=_opt_str(problem.get("request_id")) or response.headers.get("X-Request-Id"),
        payment_id=_opt_str(problem.get("payment_id")),
        idempotency_key=idempotency_key,
        problem=problem,
        retry_after=_retry_after(response.headers.get("Retry-After")),
    )


def _problem_body(response: httpx.Response) -> Mapping[str, Any]:
    content_type = response.headers.get("Content-Type", "")
    if not content_type.split(";")[0].strip().lower().endswith("json"):
        return {}
    try:
        body = response.json()
    except ValueError:
        return {}
    return body if isinstance(body, Mapping) else {}


def _retry_after(value: str | None) -> int | None:
    # Only the delay-seconds form; the API never sends an HTTP date.
    if value is None or not value.strip().isascii() or not value.strip().isdigit():
        return None
    return int(value.strip())


def _opt_str(value: object) -> str | None:
    return value if isinstance(value, str) else None
