"""Frozen value objects for agent API responses (docs/api-design.md §2).

Each ``from_json`` is a pure function from a decoded JSON object to a value object. Money fields go through
:func:`parse_units` so they are always ``int`` atomic units (D-08); unknown fields are ignored because the API
adds fields without a version bump (§1.1).
"""

from collections.abc import Mapping
from dataclasses import dataclass
from datetime import datetime
from typing import Any

from agentpay.money import parse_units, parse_units_positive

type JSONObject = Mapping[str, Any]


@dataclass(frozen=True, slots=True)
class Merchant:
    id: str
    name: str

    @classmethod
    def from_json(cls, data: JSONObject) -> "Merchant":
        return cls(id=_str(data, "id"), name=_str(data, "name"))


@dataclass(frozen=True, slots=True)
class Service:
    """One catalog entry (``GET /v1/services``). ``price`` is in atomic units."""

    id: str
    name: str
    description: str
    method: str
    gateway_url: str
    price: int
    network: str
    asset: str
    pay_to: str
    merchant: Merchant | None

    @classmethod
    def from_json(cls, data: JSONObject) -> "Service":
        merchant = data.get("merchant")
        return cls(
            id=_str(data, "id"),
            name=_str(data, "name"),
            description=_str(data, "description"),
            method=_str(data, "method"),
            gateway_url=_str(data, "gateway_url"),
            price=parse_units_positive(data.get("price")),
            network=_str(data, "network"),
            asset=_str(data, "asset"),
            pay_to=_str(data, "pay_to"),
            merchant=Merchant.from_json(_obj(merchant, "merchant")) if merchant is not None else None,
        )


@dataclass(frozen=True, slots=True)
class DailyUsage:
    limit: int
    used: int
    resets_at: datetime

    @classmethod
    def from_json(cls, data: JSONObject) -> "DailyUsage":
        return cls(
            limit=parse_units(data.get("limit")),
            used=parse_units(data.get("used")),
            resets_at=_time(data, "resets_at"),
        )


@dataclass(frozen=True, slots=True)
class Budget:
    """``GET /v1/budget``. ``available = limit - reserved - spent`` (D-11); ``daily`` is None if unlimited."""

    agent_id: str
    status: str
    limit: int
    reserved: int
    spent: int
    available: int
    daily: DailyUsage | None

    @classmethod
    def from_json(cls, data: JSONObject) -> "Budget":
        daily = data.get("daily")
        return cls(
            agent_id=_str(data, "agent_id"),
            status=_str(data, "status"),
            limit=parse_units(data.get("limit")),
            reserved=parse_units(data.get("reserved")),
            spent=parse_units(data.get("spent")),
            available=parse_units(data.get("available")),
            daily=DailyUsage.from_json(_obj(daily, "daily")) if daily is not None else None,
        )


@dataclass(frozen=True, slots=True)
class Payment:
    """A payment as the agent sees it. ``state`` is uppercase as in D-13 (``SETTLED``, ``UNKNOWN``, ...)."""

    id: str
    state: str
    service_id: str
    amount: int
    network: str
    asset: str
    pay_to: str
    payer: str | None
    tx_hash: str | None
    created_at: datetime
    settled_at: datetime | None

    @classmethod
    def from_json(cls, data: JSONObject) -> "Payment":
        return cls(
            id=_str(data, "id"),
            state=_str(data, "state"),
            service_id=_str(data, "service_id"),
            amount=parse_units_positive(data.get("amount")),
            network=_str(data, "network"),
            asset=_str(data, "asset"),
            pay_to=_str(data, "pay_to"),
            payer=_opt_str(data, "payer"),
            tx_hash=_opt_str(data, "tx_hash"),
            created_at=_time(data, "created_at"),
            settled_at=_time(data, "settled_at") if data.get("settled_at") is not None else None,
        )


@dataclass(frozen=True, slots=True)
class UpstreamResponse:
    """The seller's reply passed through by the broker. JSON bodies are in ``body``, others base64."""

    status: int
    headers: Mapping[str, str]
    body: Any = None
    body_base64: str | None = None
    truncated: bool = False

    @classmethod
    def from_json(cls, data: JSONObject) -> "UpstreamResponse":
        status = data.get("status")
        if not isinstance(status, int) or isinstance(status, bool):
            raise ValueError("response.status must be an integer")
        headers = _obj(data.get("headers", {}), "response.headers")
        return cls(
            status=status,
            headers={str(k): str(v) for k, v in headers.items()},
            body=data.get("body"),
            body_base64=_opt_str(data, "body_base64"),
            truncated=data.get("truncated") is True,
        )


@dataclass(frozen=True, slots=True)
class Purchase:
    """Result of ``POST /v1/purchases`` or ``GET /v1/purchases/{id}``.

    ``idempotency_key`` is the key the client sent (None for ``get_purchase``); retry with it safely (D-15).
    ``available`` is the budget left after the purchase when the server reports it. ``response`` is None until
    the payment finishes (a ``202``/``UNKNOWN`` purchase has none yet, D-17).
    """

    payment: Payment
    available: int | None
    response: UpstreamResponse | None
    idempotency_key: str | None
    http_status: int
    replayed: bool

    @property
    def is_final(self) -> bool:
        return self.payment.state != "UNKNOWN"

    @classmethod
    def from_json(
        cls, data: JSONObject, *, http_status: int, idempotency_key: str | None, replayed: bool
    ) -> "Purchase":
        budget = data.get("budget")
        response = data.get("response")
        return cls(
            payment=Payment.from_json(_obj(data.get("payment"), "payment")),
            available=parse_units(_obj(budget, "budget").get("available")) if budget is not None else None,
            response=UpstreamResponse.from_json(_obj(response, "response")) if response is not None else None,
            idempotency_key=idempotency_key,
            http_status=http_status,
            replayed=replayed,
        )


def _obj(value: object, name: str) -> JSONObject:
    if not isinstance(value, Mapping):
        raise ValueError(f"{name} must be a JSON object")
    return value


def _str(data: JSONObject, key: str) -> str:
    value = data.get(key)
    if not isinstance(value, str):
        raise ValueError(f"{key} must be a string")
    return value


def _opt_str(data: JSONObject, key: str) -> str | None:
    value = data.get(key)
    if value is None:
        return None
    if not isinstance(value, str):
        raise ValueError(f"{key} must be a string or null")
    return value


def _time(data: JSONObject, key: str) -> datetime:
    value = _str(data, key)
    parsed = datetime.fromisoformat(value)
    if parsed.tzinfo is None:
        raise ValueError(f"{key} must carry a UTC offset: {value!r}")
    return parsed
