// Package audit checks the financial invariants in docs/testing.md §6.
package audit

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Violation identifies a failing invariant, the affected row or duplicate group,
// and the observed values.
type Violation struct {
	Invariant string
	Subject   string
	Detail    string
}

func (v Violation) String() string {
	return fmt.Sprintf("%s %s: %s", v.Invariant, v.Subject, v.Detail)
}

// Check runs INV-1 through INV-6 against one committed snapshot. An empty result
// means the audit is clean. An error means the audit did not complete.
func Check(ctx context.Context, db *pgxpool.Pool) ([]Violation, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("begin invariant audit: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var violations []Violation
	for _, check := range sqlChecks {
		found, err := checkRows(ctx, tx, check.invariant, check.query)
		if err != nil {
			return nil, fmt.Errorf("audit %s: %w", check.invariant, err)
		}
		violations = append(violations, found...)
	}
	history, err := checkHistory(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("audit INV-6: %w", err)
	}
	violations = append(violations, history...)

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("finish invariant audit: %w", err)
	}
	return violations, nil
}

func checkRows(ctx context.Context, tx pgx.Tx, invariant, query string) ([]Violation, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var violations []Violation
	for rows.Next() {
		v := Violation{Invariant: invariant}
		if err := rows.Scan(&v.Subject, &v.Detail); err != nil {
			return nil, err
		}
		violations = append(violations, v)
	}
	return violations, rows.Err()
}
