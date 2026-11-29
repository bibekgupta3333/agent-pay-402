// Package money holds Amount, int64 atomic USDC units, and its pure parse/format rules (D-08).
//
// Everything here is a pure function: no I/O, no clock, and no floating point anywhere.
//
// Sign rules: arithmetic (Add, Sub) may produce negative amounts, because ledger postings are signed
// (system-design.md). Parsing is for inbound values and accepts only unsigned decimal digits, so Parse,
// ParseUnits and UnmarshalJSON reject "-" and "+" (architecture.md §7, api-design.md §1). Zero parses: it
// is a valid amount, and "must be positive" is a policy check made by the caller (see IsPositive).
package money
