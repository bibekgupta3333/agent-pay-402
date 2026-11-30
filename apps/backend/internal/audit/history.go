package audit

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

// Events for one payment are serialized by the versioned UPDATE in
// store.Transition. Order by event ID so equal timestamps have a stable order.
const paymentHistory = `
SELECT p.id::text, p.state, e.id, e.from_state, COALESCE(e.to_state, ''), COALESCE(e.event, '')
FROM payments p
LEFT JOIN payment_events e ON e.payment_id = p.id
ORDER BY p.id, e.id`

func checkHistory(ctx context.Context, tx pgx.Tx) ([]Violation, error) {
	rows, err := tx.Query(ctx, paymentHistory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var violations []Violation
	var history paymentReplay
	for rows.Next() {
		var id string
		var state payment.State
		var eventID *int64
		var from *string
		var to payment.State
		var event payment.Event
		if err := rows.Scan(&id, &state, &eventID, &from, &to, &event); err != nil {
			return nil, err
		}
		if id != history.id {
			violations = history.appendViolation(violations)
			history = paymentReplay{id: id, stored: state, current: payment.StateCreated}
		}
		if eventID != nil {
			history.apply(*eventID, from, to, event)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return history.appendViolation(violations), nil
}

type paymentReplay struct {
	id      string
	stored  payment.State
	current payment.State
	started bool
	problem string
}

func (p *paymentReplay) apply(id int64, from *string, to payment.State, event payment.Event) {
	if p.problem != "" {
		// The earliest invalid event explains why this payment can't be replayed.
		return
	}
	if !p.started && from == nil && to == payment.StateCreated && event == "created" {
		p.started = true
		return
	}
	p.started = true
	if from == nil {
		p.problem = fmt.Sprintf("event %d %q has no from_state, want %s", id, event, p.current)
		return
	}
	if payment.State(*from) != p.current {
		p.problem = fmt.Sprintf("event %d %q starts at %s, want %s", id, event, *from, p.current)
		return
	}
	next, err := payment.Next(p.current, event)
	if err != nil {
		p.problem = fmt.Sprintf("event %d %q from %s: %v", id, event, p.current, err)
		return
	}
	if next != to {
		p.problem = fmt.Sprintf("event %d %q ends at %s, want %s", id, event, to, next)
		return
	}
	p.current = next
}

func (p paymentReplay) appendViolation(violations []Violation) []Violation {
	detail := p.problem
	if detail == "" && p.current != p.stored {
		detail = fmt.Sprintf("history ends at %s, stored state is %s", p.current, p.stored)
	}
	if detail == "" && p.stored == payment.StateApproved {
		detail = "APPROVED cannot be a committed state"
	}
	if p.id == "" || detail == "" {
		return violations
	}
	return append(violations, Violation{Invariant: "INV-6", Subject: "payment " + p.id, Detail: detail})
}
