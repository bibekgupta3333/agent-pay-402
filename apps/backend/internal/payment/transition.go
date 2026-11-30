package payment

import (
	"errors"
	"fmt"
)

// State is a payment's position in the D-13 state machine.
type State string

const (
	StateCreated   State = "CREATED"
	StateApproved  State = "APPROVED"
	StateDenied    State = "DENIED"
	StateReserved  State = "RESERVED"
	StateSigned    State = "SIGNED"
	StateSubmitted State = "SUBMITTED"
	StateSettled   State = "SETTLED"
	StateFailed    State = "FAILED"
	StateUnknown   State = "UNKNOWN"
)

// Event is an input to the D-13 state machine.
type Event string

const (
	EventPolicyAllow        Event = "policy_allow"
	EventPolicyDeny         Event = "policy_deny"
	EventInsufficientBudget Event = "insufficient_budget"
	EventReserve            Event = "reserve"
	EventSign               Event = "sign"
	EventAbandon            Event = "abandon"
	EventSubmit             Event = "submit"
	EventSettleOK           Event = "settle_ok"
	EventSettleRejected     Event = "settle_rejected"
	EventOutcomeUnknown     Event = "outcome_unknown"
	EventChainUsed          Event = "chain_used"
	EventChainExpiredUnused Event = "chain_expired_unused"
)

var (
	ErrIllegalTransition = errors.New("payment: illegal transition")
	ErrTerminal          = fmt.Errorf("%w: terminal state", ErrIllegalTransition)
)

type transition struct {
	state State
	event Event
}

// Next returns the next state or an empty state and an error.
// D-13: the caller commits approval and reservation together. A failed
// reservation rolls back to CREATED before EventInsufficientBudget.
// The restart sweep emits EventAbandon when less than 30 seconds remain
// before authorization expiry, and the reconciler emits the chain events.
func Next(state State, event Event) (State, error) {
	switch state {
	case StateDenied, StateSettled, StateFailed:
		return "", ErrTerminal
	}

	switch (transition{state, event}) {
	case transition{StateCreated, EventPolicyAllow}:
		return StateApproved, nil
	case transition{StateCreated, EventPolicyDeny},
		transition{StateCreated, EventInsufficientBudget}:
		return StateDenied, nil
	case transition{StateApproved, EventReserve}:
		return StateReserved, nil
	case transition{StateReserved, EventSign}:
		return StateSigned, nil
	case transition{StateSigned, EventSubmit}:
		return StateSubmitted, nil
	case transition{StateSubmitted, EventSettleOK},
		transition{StateUnknown, EventChainUsed}:
		return StateSettled, nil
	case transition{StateReserved, EventAbandon},
		transition{StateSigned, EventAbandon},
		transition{StateSubmitted, EventSettleRejected},
		transition{StateUnknown, EventChainExpiredUnused}:
		return StateFailed, nil
	case transition{StateSubmitted, EventOutcomeUnknown}:
		return StateUnknown, nil
	default:
		return "", ErrIllegalTransition
	}
}
