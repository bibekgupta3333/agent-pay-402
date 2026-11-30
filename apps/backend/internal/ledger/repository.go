package ledger

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// ErrAccountNotFound indicates that a posting or balance lookup used an unknown account code.
var ErrAccountNotFound = errors.New("ledger: account not found")

// Ledger appends journal entries in caller-owned transactions and reads committed balances.
type Ledger struct {
	pool *pgxpool.Pool
}

// New builds a ledger over the supplied pool. The caller owns the pool.
func New(pool *pgxpool.Pool) *Ledger {
	if pool == nil {
		panic("ledger.New: nil pool")
	}
	return &Ledger{pool: pool}
}

// Post validates the entry and appends it to tx (D-09). The returned ID is usable
// within tx. The caller owns commit and rollback, including the deferred balance check.
func (l *Ledger) Post(ctx context.Context, tx pgx.Tx, entry Entry) (int64, error) {
	if err := Balanced(entry); err != nil {
		return 0, fmt.Errorf("post journal entry: %w", err)
	}

	codes := make([]string, len(entry.Postings))
	amounts := make([]int64, len(entry.Postings))
	for i, posting := range entry.Postings {
		codes[i], amounts[i] = posting.Account, int64(posting.Amount)
	}

	// Gate the journal insert on resolving every account. The statement appends
	// both the journal and its postings atomically and never auto-creates accounts.
	const query = `
WITH resolved AS (
    SELECT a.id AS account_id, p.amount
    FROM unnest($5::text[], $6::bigint[]) AS p(code, amount)
    LEFT JOIN accounts a ON a.code = p.code
), journal AS (
    INSERT INTO journal_entries (kind, payment_id, sale_id, reverses)
    SELECT $1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, NULLIF($4::bigint, 0)
    WHERE NOT EXISTS (SELECT 1 FROM resolved WHERE account_id IS NULL)
    RETURNING id
), posted AS (
    INSERT INTO postings (entry_id, account_id, amount)
    SELECT journal.id, resolved.account_id, resolved.amount FROM journal CROSS JOIN resolved
)
SELECT id FROM journal`
	var id int64
	err := tx.QueryRow(ctx, query, string(entry.Kind), entry.PaymentID, entry.SaleID, entry.Reverses, codes, amounts).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("post journal entry: %w", ErrAccountNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("post journal entry: %w", err)
	}
	return id, nil
}

// Balance returns the signed sum of committed postings for an account in atomic USDC units.
// An existing account with no postings has zero balance. Totals outside int64 return money.ErrOverflow.
func (l *Ledger) Balance(ctx context.Context, account string) (money.Amount, error) {
	const query = `
SELECT COALESCE(SUM(p.amount), 0)::text
FROM accounts a
LEFT JOIN postings p ON p.account_id = a.id
WHERE a.code = $1
GROUP BY a.id`
	var total string
	err := l.pool.QueryRow(ctx, query, account).Scan(&total)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("balance for %q: %w", account, ErrAccountNotFound)
	}
	if err != nil {
		return 0, fmt.Errorf("balance for %q: %w", account, err)
	}

	// PostgreSQL sums BIGINT as NUMERIC. Check the exact total before narrowing to Amount.
	amount, err := strconv.ParseInt(total, 10, 64)
	if errors.Is(err, strconv.ErrRange) {
		return 0, fmt.Errorf("balance for %q: %w", account, money.ErrOverflow)
	}
	if err != nil {
		return 0, fmt.Errorf("parse balance for %q: %w", account, err)
	}
	return money.Amount(amount), nil
}
