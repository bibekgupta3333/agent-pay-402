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


class ApiError(AgentPayError):
    """A non-2xx response; also the fallback for problem codes without a dedicated class."""


class TransportFailure(AgentPayError):
    """The request never got an HTTP response (connect error, timeout, ...). The outcome is unknown:
    retry a purchase with the same ``idempotency_key`` (D-15, D-17)."""


class ProtocolError(AgentPayError):
    """A 2xx response whose body breaks the API contract (bad JSON, missing field, bad money string)."""


def error_from_response(response: httpx.Response, *, idempotency_key: str | None = None) -> AgentPayError:
    """Build the exception for a non-2xx response (pure apart from reading the response)."""
    problem = _problem_body(response)
    code = _opt_str(problem.get("code"))
    title = _opt_str(problem.get("title"))
    detail = _opt_str(problem.get("detail"))
    message = f"{response.status_code} {code or 'error'}: {detail or title or response.reason_phrase}"
    return ApiError(
        message,
        status=response.status_code,
        code=code,
        title=title,
        detail=detail,
        request_id=_opt_str(problem.get("request_id")) or response.headers.get("X-Request-Id"),
        payment_id=_opt_str(problem.get("payment_id")),
        idempotency_key=idempotency_key,
        problem=problem,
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


def _opt_str(value: object) -> str | None:
    return value if isinstance(value, str) else None
