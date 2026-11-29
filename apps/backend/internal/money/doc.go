// Package money holds Amount, int64 atomic USDC units, and its pure parse/format rules (D-08).
//
// Everything here is a pure function: no I/O, no clock, and no floating point anywhere.
//
// Sign rules: arithmetic (Add, Sub, Sum, Neg) may produce negative amounts, because ledger postings are
// signed (system-design.md). Parse and ParseUnits are for inbound values and accept only unsigned
// digits. Zero parses: it is a valid amount; API boundaries use ParsePositive or ParseUnitsPositive,
// which reject it with ErrNotPositive. JSON is a string of canonical atomic units with an optional "-",
// so MarshalJSON and UnmarshalJSON round-trip signed ledger amounts byte for byte.
//
// Postgres: columns are BIGINT and pgx scans and encodes Amount through its int64 underlying type
// directly, so Amount deliberately has no driver.Valuer or sql.Scanner.
package money
