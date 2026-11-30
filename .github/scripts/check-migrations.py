#!/usr/bin/env python3
"""Check forward migrations for column changes that require a contract release."""

from pathlib import Path
import re
import sys

ROOT = Path(__file__).resolve().parents[2]
MIGRATIONS = ROOT / "apps/backend/migrations"

# Hide SQL comments and quoted text before looking at statement and action boundaries.
SQL_TEXT = re.compile(
    r"""--[^\n]*|/\*.*?\*/|"(?:""|[^"])*"|'(?:''|[^'])*'"""
    r"""|(?P<dollar>\$(?:[a-zA-Z_]\w*)?\$).*?(?P=dollar)""",
    re.DOTALL,
)
IDENTIFIER = r"[a-z_][\w$]*"
ALTER_TABLE = re.compile(
    rf"^\s*ALTER\s+TABLE\s+(?:IF\s+EXISTS\s+)?(?:ONLY\s+)?"
    rf"{IDENTIFIER}(?:\s*\.\s*{IDENTIFIER})?(?:\s*\*)?(?=\s|$)",
    re.IGNORECASE,
)
COLUMN_CHANGE = re.compile(
    r"(?:^|,)\s*(DROP|RENAME)\s+(?!(?:CONSTRAINT|TO)\b)",
    re.IGNORECASE,
)


def main():
    failed = False
    for path in sorted(MIGRATIONS.glob("*.sql")):
        sql = SQL_TEXT.sub(
            lambda match: " quoted_identifier " if match[0].startswith('"') else " ",
            path.read_text(encoding="utf-8"),
        )
        for statement in sql.split(";"):
            table = ALTER_TABLE.match(statement)
            if table is None:
                continue
            for change in COLUMN_CHANGE.finditer(statement[table.end():]):
                failed = True
                print(
                    f"{path.relative_to(ROOT)}: ALTER TABLE {change[1].upper()} column "
                    "requires a later contract release (see migrations/README.md)",
                    file=sys.stderr,
                )
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
