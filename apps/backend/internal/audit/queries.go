package audit

var sqlChecks = [...]struct {
	invariant string
	query     string
}{
	{"INV-1", balancedLedger},
	{"INV-2", budgetCounters},
	{"INV-3", budgetLimits},
	{"INV-4", uniqueSettlements},
	{"INV-5", paymentReservations},
	{"INV-5", agentReservations},
}

// Start from the journal so entries with no postings are visible too. SUM of
// BIGINT is NUMERIC in Postgres, so corrupt totals outside int64 stay reportable.
const balancedLedger = `
SELECT 'journal entry ' || j.id,
       format('posting sum=%s, posting count=%s', COALESCE(SUM(p.amount), 0), COUNT(p.id))
FROM journal_entries j
LEFT JOIN postings p ON p.entry_id = j.id
GROUP BY j.id
HAVING COALESCE(SUM(p.amount), 0) <> 0 OR COUNT(p.id) < 2
ORDER BY j.id`

const budgetCounters = `
WITH balances AS (
    SELECT a.agent_id,
           SUM(p.amount) FILTER (WHERE a.code = 'agent:' || a.agent_id || ':available') AS available,
           SUM(p.amount) FILTER (WHERE a.code = 'agent:' || a.agent_id || ':reserved') AS reserved,
           SUM(p.amount) FILTER (WHERE a.code = 'agent:' || a.agent_id || ':spent') AS spent
    FROM accounts a
    JOIN postings p ON p.account_id = a.id
    WHERE a.kind IN ('agent_available', 'agent_reserved', 'agent_spent')
    GROUP BY a.agent_id
), counters AS (
    SELECT agent_id, reserved, spent, limit_amount::numeric - reserved - spent AS available
    FROM budgets
)
SELECT 'agent ' || a.id,
       format('budget reserved=%s, spent=%s, available=%s; ledger reserved=%s, spent=%s, available=%s',
              COALESCE(b.reserved::text, 'missing'), COALESCE(b.spent::text, 'missing'),
              COALESCE(b.available::text, 'missing'),
              COALESCE(l.reserved, 0), COALESCE(l.spent, 0), COALESCE(l.available, 0))
FROM agents a
LEFT JOIN counters b ON b.agent_id = a.id
LEFT JOIN balances l ON l.agent_id = a.id
WHERE b.reserved IS DISTINCT FROM COALESCE(l.reserved, 0)
   OR b.spent IS DISTINCT FROM COALESCE(l.spent, 0)
   OR b.available IS DISTINCT FROM COALESCE(l.available, 0)
ORDER BY a.id`

const budgetLimits = `
SELECT 'agent ' || agent_id,
       format('reserved=%s, spent=%s, limit=%s', reserved, spent, limit_amount)
FROM budgets
WHERE reserved < 0 OR spent < 0 OR reserved::numeric + spent > limit_amount
ORDER BY agent_id`

const uniqueSettlements = `
SELECT format('payer %s nonce 0x%s', lower(payer), encode(nonce, 'hex')) AS subject,
       'settled payments: ' || string_agg(id::text, ', ' ORDER BY id) AS detail
FROM payments
WHERE state = 'SETTLED' AND nonce IS NOT NULL
GROUP BY lower(payer), nonce
HAVING COUNT(*) > 1
UNION ALL
SELECT format('agent %s idempotency key %L', agent_id, idempotency_key),
       'settled payments: ' || string_agg(id::text, ', ' ORDER BY id)
FROM payments
WHERE state = 'SETTLED'
GROUP BY agent_id, idempotency_key
HAVING COUNT(*) > 1
UNION ALL
SELECT 'transaction ' || tx_hash,
       'payments: ' || string_agg(id::text, ', ' ORDER BY id)
FROM payments
WHERE tx_hash IS NOT NULL
GROUP BY tx_hash
HAVING COUNT(*) > 1
ORDER BY subject, detail`

const reservingStates = "('RESERVED', 'SIGNED', 'SUBMITTED', 'UNKNOWN')"

// Count journal entries once each even when they have several postings. Per-payment
// totals only include postings to that payment's own agent accounts.
const paymentReservations = `
WITH balances AS (
    SELECT j.payment_id,
           SUM(l.amount) FILTER (WHERE a.code = 'agent:' || p.agent_id || ':reserved') AS reserved,
           SUM(l.amount) FILTER (WHERE a.code = 'agent:' || p.agent_id || ':spent') AS spent,
           COUNT(DISTINCT j.id) FILTER (WHERE j.kind = 'settle') AS settle_count
    FROM journal_entries j
    JOIN payments p ON p.id = j.payment_id
    LEFT JOIN postings l ON l.entry_id = j.id
    LEFT JOIN accounts a ON a.id = l.account_id AND a.agent_id = p.agent_id
    GROUP BY j.payment_id
), expected AS (
    SELECT id, state,
           CASE WHEN state IN ` + reservingStates + `
                THEN amount ELSE 0 END AS reserved,
           CASE WHEN state = 'SETTLED' THEN amount ELSE 0 END AS spent,
           CASE WHEN state = 'SETTLED' THEN 1 ELSE 0 END AS settle_count
    FROM payments
)
SELECT 'payment ' || e.id,
       format('%s: reserved=%s (want %s), spent=%s (want %s), settle entries=%s (want %s)',
              e.state, COALESCE(b.reserved, 0), e.reserved, COALESCE(b.spent, 0), e.spent,
              COALESCE(b.settle_count, 0), e.settle_count)
FROM expected e
LEFT JOIN balances b ON b.payment_id = e.id
WHERE COALESCE(b.reserved, 0) <> e.reserved
   OR COALESCE(b.spent, 0) <> e.spent
   OR COALESCE(b.settle_count, 0) <> e.settle_count
ORDER BY e.id`

// The per-agent total detects holds without an associated payment, which the
// per-payment query cannot see. INV-2 separately ties this counter to the ledger.
const agentReservations = `
WITH in_flight AS (
    SELECT agent_id, SUM(amount::numeric) AS reserved
    FROM payments
    WHERE state IN ` + reservingStates + `
    GROUP BY agent_id
)
SELECT 'agent ' || b.agent_id,
       format('budget reserved=%s, in-flight payment total=%s', b.reserved, COALESCE(p.reserved, 0))
FROM budgets b
LEFT JOIN in_flight p ON p.agent_id = b.agent_id
WHERE b.reserved::numeric <> COALESCE(p.reserved, 0)
ORDER BY b.agent_id`
