"""``AgentPayClient``: a small synchronous client for the agent API (docs/api-design.md §2, D-29)."""

import re
import uuid
from collections.abc import Callable, Mapping
from types import TracebackType
from typing import Any, Self
from urllib.parse import quote

import httpx

from agentpay.errors import AgentPayError, ProtocolError, TransportFailure, error_from_response
from agentpay.models import Budget, JSONObject, Purchase, Service
from agentpay.money import format_units, parse_units_positive

DEFAULT_TIMEOUT = httpx.Timeout(30.0, connect=5.0)
"""5 s to connect; 30 s each for read, write and pool acquisition. httpx applies these per operation, not as a
total deadline, so a purchase that waits on the seller and facilitator gets up to 30 s between bytes."""

_IDEMPOTENCY_KEY = re.compile(r"[\x20-\x7e]{1,128}")  # 1-128 printable ASCII (api-design §1.4)
_MAX_PAGES = 100  # guard against a server that never ends pagination


class AgentPayClient:
    """Client for one agent key. Not thread-safe across ``close()``; one instance per agent is enough.

    The API key is only ever placed in the ``Authorization`` header. It is never logged, and ``repr()``
    redacts it (D-20).
    """

    def __init__(
        self,
        base_url: str,
        api_key: str,
        *,
        transport: httpx.BaseTransport | None = None,
        timeout: httpx.Timeout | float = DEFAULT_TIMEOUT,
    ) -> None:
        if not api_key or api_key.strip() != api_key or any(c in api_key for c in "\r\n"):
            raise ValueError("api_key must be a non-empty token without surrounding whitespace")
        self._base_url = base_url.rstrip("/")
        self._http = httpx.Client(
            base_url=self._base_url,
            headers={"Authorization": f"Bearer {api_key}", "Accept": "application/json"},
            transport=transport,
            timeout=timeout,
            follow_redirects=False,
        )

    def __repr__(self) -> str:
        return f"AgentPayClient(base_url={self._base_url!r}, api_key='***')"

    def __enter__(self) -> Self:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc: BaseException | None,
        tb: TracebackType | None,
    ) -> None:
        self.close()

    def close(self) -> None:
        self._http.close()

    # --- catalog -------------------------------------------------------------------------------------------

    def list_services(self) -> list[Service]:
        """Every catalog entry, following ``next_cursor`` until the last page."""
        services: list[Service] = []
        cursor: str | None = None
        for _ in range(_MAX_PAGES):
            params = {"cursor": cursor} if cursor else None
            response = self._send("GET", "/v1/services", params=params)
            body = self._json(response)
            services.extend(self._parse(Service.from_json, item) for item in self._list(body, "data"))
            cursor = body.get("next_cursor")
            if cursor is None:
                return services
            if not isinstance(cursor, str) or not cursor:
                raise ProtocolError(
                    "next_cursor must be a non-empty string or null", status=response.status_code
                )
        raise ProtocolError(f"pagination did not end after {_MAX_PAGES} pages")

    def get_service(self, service_id: str) -> Service:
        response = self._send("GET", f"/v1/services/{_segment(service_id)}")
        return self._parse(Service.from_json, self._json(response))

    # --- budget --------------------------------------------------------------------------------------------

    def get_budget(self) -> Budget:
        response = self._send("GET", "/v1/budget")
        return self._parse(Budget.from_json, self._json(response))

    # --- purchases -----------------------------------------------------------------------------------------

    def purchase(
        self,
        service_id: str,
        request: Mapping[str, Any] | None = None,
        idempotency_key: str | None = None,
        *,
        max_amount: int | None = None,
    ) -> Purchase:
        """Buy one call to ``service_id`` through the broker (``POST /v1/purchases``).

        ``idempotency_key`` defaults to a fresh UUID4. The key is returned on the result and attached to every
        exception, so a retry after any failure reuses it and gets the same payment back, never a second one
        (D-15). A ``202`` result has ``payment.state == "UNKNOWN"``: the budget stays reserved until the
        reconciler decides (D-17); poll :meth:`get_purchase`.
        """
        key = str(uuid.uuid4()) if idempotency_key is None else idempotency_key
        if _IDEMPOTENCY_KEY.fullmatch(key) is None:
            raise ValueError("idempotency_key must be 1-128 printable ASCII characters")
        body: dict[str, Any] = {"service_id": service_id}
        if request is not None:
            body["request"] = dict(request)
        if max_amount is not None:
            # parse(format(x)) checks the type, the range and positivity with the same rules as the server.
            body["max_amount"] = format_units(parse_units_positive(format_units(max_amount)))
        response = self._send(
            "POST", "/v1/purchases", json=body, headers={"Idempotency-Key": key}, idempotency_key=key
        )
        return self._purchase(response, idempotency_key=key)

    def get_purchase(self, payment_id: str) -> Purchase:
        response = self._send("GET", f"/v1/purchases/{_segment(payment_id)}")
        return self._purchase(response, idempotency_key=None)

    # --- plumbing ------------------------------------------------------------------------------------------

    def _send(
        self,
        method: str,
        path: str,
        *,
        params: Mapping[str, str] | None = None,
        json: Mapping[str, Any] | None = None,
        headers: Mapping[str, str] | None = None,
        idempotency_key: str | None = None,
    ) -> httpx.Response:
        try:
            response = self._http.request(method, path, params=params, json=json, headers=headers)
        except httpx.TransportError as err:
            raise TransportFailure(
                f"{method} {path}: {type(err).__name__}", idempotency_key=idempotency_key
            ) from err
        except httpx.RequestError as err:
            # DecodingError, TooManyRedirects: the server answered but the reply is unusable. A purchase may
            # still have happened, so the key travels with the error like every other failure (D-15).
            raise ProtocolError(
                f"{method} {path}: {type(err).__name__}", idempotency_key=idempotency_key
            ) from err
        if not response.is_success:
            raise error_from_response(response, idempotency_key=idempotency_key)
        return response

    def _purchase(self, response: httpx.Response, *, idempotency_key: str | None) -> Purchase:
        body = self._json(response, idempotency_key=idempotency_key)
        try:
            return Purchase.from_json(
                body,
                http_status=response.status_code,
                idempotency_key=idempotency_key,
                replayed=response.headers.get("Idempotent-Replayed", "").lower() == "true",
            )
        except ValueError as err:
            raise ProtocolError(
                f"invalid purchase response: {err}",
                status=response.status_code,
                idempotency_key=idempotency_key,
            ) from err

    @staticmethod
    def _json(response: httpx.Response, *, idempotency_key: str | None = None) -> JSONObject:
        try:
            body = response.json()
        except ValueError as err:
            raise ProtocolError(
                "response is not JSON", status=response.status_code, idempotency_key=idempotency_key
            ) from err
        if not isinstance(body, Mapping):
            raise ProtocolError(
                "response is not a JSON object", status=response.status_code, idempotency_key=idempotency_key
            )
        return body

    @staticmethod
    def _list(body: JSONObject, key: str) -> list[JSONObject]:
        items = body.get(key)
        if not isinstance(items, list) or not all(isinstance(i, Mapping) for i in items):
            raise ProtocolError(f"{key} must be a list of JSON objects")
        return items

    @staticmethod
    def _parse[T](factory: Callable[[JSONObject], T], data: JSONObject) -> T:
        try:
            return factory(data)
        except ValueError as err:
            raise ProtocolError(f"invalid response: {err}") from err


def _segment(value: str) -> str:
    """Quote an ID for use as one path segment, so ``../admin`` can never change the route."""
    if not value:
        raise ValueError("id must not be empty")
    return quote(value, safe="")


__all__ = ["DEFAULT_TIMEOUT", "AgentPayClient", "AgentPayError"]
