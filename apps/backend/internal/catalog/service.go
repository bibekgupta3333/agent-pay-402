package catalog

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// NetworkBaseSepolia is the only network a service may be priced on (D-06).
const NetworkBaseSepolia = "eip155:84532"

// ErrNotFound means no service has the requested ID.
var ErrNotFound = errors.New("catalog: service not found")

// ErrInvalidService wraps every reason a catalog row is unusable.
var ErrInvalidService = errors.New("catalog: invalid service")

// Merchant is the seller behind a service (seeded only, D-24).
type Merchant struct {
	ID   string
	Name string
}

// Service is one seeded catalog entry (D-24). It is a value: nothing edits it at runtime.
type Service struct {
	ID                string
	Merchant          Merchant
	Name              string
	Description       string
	Method            string // GET or POST
	GatewayPath       string // e.g. /paid/market-data, served by the gateway
	UpstreamURL       string // admin only; never shown to agents
	Price             money.Amount
	Network           string
	Asset             string // lowercase 0x address
	PayTo             string // lowercase 0x address
	MaxTimeoutSeconds int
}

var (
	uuidRe        = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	addressRe     = regexp.MustCompile(`^0x[0-9a-f]{40}$`)
	gatewayPathRe = regexp.MustCompile(`^/[a-z0-9/_-]+$`)
)

// IsID reports whether s is a canonical lowercase UUID, the only form service IDs take. Pure.
func IsID(s string) bool { return uuidRe.MatchString(s) }

// Validate checks the rules a service must satisfy before it is priced or shown, mirroring the
// table's CHECKs so a hand-edited row cannot reach a buyer. Pure.
func Validate(s Service) error {
	var errs []error
	if !IsID(s.ID) {
		errs = append(errs, fmt.Errorf("id %q is not a UUID", s.ID))
	}
	if !IsID(s.Merchant.ID) {
		errs = append(errs, fmt.Errorf("merchant id %q is not a UUID", s.Merchant.ID))
	}
	if s.Name == "" {
		errs = append(errs, errors.New("empty name"))
	}
	if s.Method != "GET" && s.Method != "POST" {
		errs = append(errs, fmt.Errorf("method %q (want GET or POST)", s.Method))
	}
	if !gatewayPathRe.MatchString(s.GatewayPath) {
		errs = append(errs, fmt.Errorf("gateway path %q", s.GatewayPath))
	}
	if s.UpstreamURL == "" {
		errs = append(errs, errors.New("empty upstream url"))
	}
	// D-08: a price is a positive count of atomic units.
	if !s.Price.IsPositive() {
		errs = append(errs, fmt.Errorf("price %s is not positive", s.Price))
	}
	// D-06: testnet only.
	if s.Network != NetworkBaseSepolia {
		errs = append(errs, fmt.Errorf("network %q (want %s)", s.Network, NetworkBaseSepolia))
	}
	if !addressRe.MatchString(s.Asset) {
		errs = append(errs, fmt.Errorf("asset %q is not a lowercase address", s.Asset))
	}
	if !addressRe.MatchString(s.PayTo) {
		errs = append(errs, fmt.Errorf("pay_to %q is not a lowercase address", s.PayTo))
	}
	if s.MaxTimeoutSeconds < 10 || s.MaxTimeoutSeconds > 600 {
		errs = append(errs, fmt.Errorf("max timeout %ds (want 10..600)", s.MaxTimeoutSeconds))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w %s: %w", ErrInvalidService, s.ID, errors.Join(errs...))
	}
	return nil
}
