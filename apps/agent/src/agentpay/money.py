"""Money as int atomic USDC units (D-08). Pure functions, no floats anywhere.

The wire form is a JSON string matching ``^-?(0|[1-9][0-9]{0,17})$`` (docs/api-design.md §1.3): no leading
zeros, at most 18 digits, no ``-0``, no decimals, no exponents, and never a JSON number.
"""

import re

UNITS_PER_USDC = 1_000_000
"""USDC has 6 decimals: ``1 USDC == 1_000_000`` atomic units."""

_DECIMALS = 6
# [0-9] rather than \\d: \\d also matches non-ASCII digits such as "٣".
_CANONICAL = re.compile(r"-?(0|[1-9][0-9]{0,17})")


def parse_units(value: object) -> int:
    """Parse a canonical atomic-unit string (signed) into an ``int``.

    Raises ``ValueError`` for anything that is not exactly canonical, including JSON numbers that arrive as
    ``int``/``float``/``bool``, so a float can never sneak into a money value.
    """
    if not isinstance(value, str):
        raise ValueError(f"money must be a canonical unit string, got {type(value).__name__}")
    if _CANONICAL.fullmatch(value) is None or value == "-0":
        raise ValueError(f"not a canonical unit string: {value!r}")
    return int(value)


def parse_units_positive(value: object) -> int:
    """Like :func:`parse_units` but the amount must be greater than zero (prices, amounts to pay)."""
    units = parse_units(value)
    if units <= 0:
        raise ValueError(f"amount must be positive: {value!r}")
    return units


def format_units(units: int) -> str:
    """Format an ``int`` as the canonical wire string; the inverse of :func:`parse_units`."""
    _require_int(units)
    text = str(units)
    if _CANONICAL.fullmatch(text) is None:
        raise ValueError(f"amount out of range: {units}")
    return text


def format_usdc(units: int) -> str:
    """Format atomic units for display with integer math: ``50000 -> "0.05"``, ``1 -> "0.000001"``.

    At least two decimals are kept (``1_000_000 -> "1.00"``); trailing zeros beyond that are dropped.
    """
    _require_int(units)
    sign = "-" if units < 0 else ""
    whole, frac = divmod(abs(units), UNITS_PER_USDC)
    digits = f"{frac:0{_DECIMALS}d}".rstrip("0").ljust(2, "0")
    return f"{sign}{whole}.{digits}"


def _require_int(units: object) -> None:
    # bool is an int subclass; True is not one atomic unit.
    if not isinstance(units, int) or isinstance(units, bool):
        raise TypeError(f"money must be int atomic units, got {type(units).__name__}")
