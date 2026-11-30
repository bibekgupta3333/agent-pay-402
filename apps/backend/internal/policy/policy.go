package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// Policy contains the two configurable spending rules. A nil limit is unlimited.
// A zero limit permits zero spend.
type Policy struct {
	PerPurchaseMax *money.Amount `json:"per_purchase_max,omitempty"`
	DailyLimit     *money.Amount `json:"daily_limit,omitempty"`
}

// Validate checks that configured limits are non-negative and fit the money wire format.
func (p Policy) Validate() error {
	for _, limit := range []struct {
		field  string
		amount *money.Amount
	}{
		{"per_purchase_max", p.PerPurchaseMax},
		{"daily_limit", p.DailyLimit},
	} {
		if limit.amount == nil {
			continue
		}
		if _, err := money.ParseUnits(limit.amount.String()); err != nil {
			return fmt.Errorf("policy: %s: %w", limit.field, err)
		}
	}
	return nil
}

// UnmarshalJSON reads a complete replacement policy with exact, non-repeated rule names.
// Missing and null limits both decode to nil.
func (p *Policy) UnmarshalJSON(data []byte) error {
	if !json.Valid(data) {
		return errors.New("policy: invalid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return errors.New("policy: expected a JSON object")
	}

	var next Policy
	fields := map[string]**money.Amount{
		"per_purchase_max": &next.PerPurchaseMax,
		"daily_limit":      &next.DailyLimit,
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		field := key.(string) // The validated JSON is an object.
		limit, ok := fields[field]
		if !ok {
			return fmt.Errorf("policy: unexpected or repeated field %q", field)
		}
		delete(fields, field)
		if err := dec.Decode(limit); err != nil {
			return fmt.Errorf("policy: %s: %w", field, err)
		}
	}
	if err := next.Validate(); err != nil {
		return err
	}
	*p = next
	return nil
}
