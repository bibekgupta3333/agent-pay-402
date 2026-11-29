"""Python client for the AgentPay agent API (docs/api-design.md §2)."""

from agentpay.client import DEFAULT_TIMEOUT, AgentPayClient
from agentpay.errors import (
    AgentPayError,
    ApiError,
    IdempotencyConflict,
    InsufficientBudget,
    NotFound,
    PolicyDenied,
    PriceExceedsMax,
    ProtocolError,
    RateLimited,
    RequestInProgress,
    TransportFailure,
    Unauthorized,
)
from agentpay.models import Budget, DailyUsage, Merchant, Payment, Purchase, Service, UpstreamResponse
from agentpay.money import UNITS_PER_USDC, format_units, format_usdc, parse_units, parse_units_positive

__version__ = "0.1.0"

__all__ = [
    "DEFAULT_TIMEOUT",
    "UNITS_PER_USDC",
    "AgentPayClient",
    "AgentPayError",
    "ApiError",
    "Budget",
    "DailyUsage",
    "IdempotencyConflict",
    "InsufficientBudget",
    "Merchant",
    "NotFound",
    "Payment",
    "PolicyDenied",
    "PriceExceedsMax",
    "ProtocolError",
    "Purchase",
    "RateLimited",
    "RequestInProgress",
    "Service",
    "TransportFailure",
    "Unauthorized",
    "UpstreamResponse",
    "__version__",
    "format_units",
    "format_usdc",
    "parse_units",
    "parse_units_positive",
]
