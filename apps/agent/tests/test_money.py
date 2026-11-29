import pytest

from agentpay.money import format_units, format_usdc, parse_units, parse_units_positive


@pytest.mark.parametrize(
    ("text", "units"),
    [
        ("0", 0),
        ("1", 1),
        ("50000", 50_000),
        ("-50000", -50_000),
        ("999999999999999999", 999_999_999_999_999_999),
        ("-999999999999999999", -999_999_999_999_999_999),
    ],
)
def test_parse_units_accepts_canonical(text: str, units: int) -> None:
    assert parse_units(text) == units
    assert format_units(units) == text


@pytest.mark.parametrize(
    "text",
    [
        "",
        "-",
        "-0",
        "00",
        "01",
        "-01",
        "+1",
        " 1",
        "1 ",
        "1\n",
        "0.5",
        "1.0",
        "1e6",
        "1_000",
        "0x10",
        "1000000000000000000",  # 19 digits
        "٣",  # Arabic-Indic digit: int() would accept it
        "NaN",
        "inf",
    ],
)
def test_parse_units_rejects_non_canonical(text: str) -> None:
    with pytest.raises(ValueError, match="canonical"):
        parse_units(text)


@pytest.mark.parametrize("value", [50000, 0.05, 1.0, True, None, b"1"])
def test_parse_units_rejects_non_strings(value: object) -> None:
    with pytest.raises(ValueError, match="canonical unit string"):
        parse_units(value)


def test_parse_units_positive() -> None:
    assert parse_units_positive("1") == 1
    for text in ("0", "-1"):
        with pytest.raises(ValueError, match="positive"):
            parse_units_positive(text)


@pytest.mark.parametrize(
    ("units", "text"),
    [
        (0, "0.00"),
        (1, "0.000001"),
        (50_000, "0.05"),
        (312_000, "0.312"),
        (1_000_000, "1.00"),
        (1_234_567, "1.234567"),
        (-50_000, "-0.05"),
        (999_999_999_999_999_999, "999999999999.999999"),
    ],
)
def test_format_usdc(units: int, text: str) -> None:
    assert format_usdc(units) == text


@pytest.mark.parametrize("value", [0.05, True, "50000"])
def test_formatters_reject_non_int(value: object) -> None:
    with pytest.raises(TypeError):
        format_usdc(value)  # type: ignore[arg-type]
    with pytest.raises(TypeError):
        format_units(value)  # type: ignore[arg-type]


def test_format_units_rejects_out_of_range() -> None:
    with pytest.raises(ValueError, match="out of range"):
        format_units(10**18)
