package demo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/agent"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/httpapi"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ids"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/ratelimit"
)

var (
	ErrInProgress = errors.New("a demo operation is already in progress")
	ErrScenario   = errors.New("unknown demo scenario")
)

// Backend provisions agents and reads the committed financial effects of a run.
type Backend interface {
	Reset(context.Context, string, string, money.Amount) (agent.Created, error)
	Observe(context.Context, string) (Observation, error)
}

// Buyer sends one request through the real agent purchase endpoint.
type Buyer interface {
	Purchase(context.Context, agent.APIKey, string, string) (PurchaseResult, error)
}

type Identity struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Status agent.Status `json:"status"`
}

type Budget struct {
	Limit     money.Amount `json:"limit"`
	Spent     money.Amount `json:"spent"`
	Reserved  money.Amount `json:"reserved"`
	Available money.Amount `json:"available"`
}

// PolicyView is the dashboard's demo policy shape.
type PolicyView struct {
	PerTxMax   money.Amount `json:"per_tx_max"`
	DailyLimit money.Amount `json:"daily_limit"`
}

type ResetResult struct {
	Agent           Identity   `json:"agent"`
	Budget          Budget     `json:"budget"`
	Policy          PolicyView `json:"policy"`
	PreviousAgentID *string    `json:"previous_agent_id"`
}

type Step struct {
	N      int    `json:"n"`
	Action string `json:"action"`
	Detail string `json:"detail"`
	Result any    `json:"result"`
}

type Run struct {
	ID         string    `json:"run_id"`
	Scenario   string    `json:"scenario"`
	AgentID    string    `json:"agent_id"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Passed     bool      `json:"passed"`
	Steps      []Step    `json:"steps"`
	Checks     []Check   `json:"checks"`
}

type PaymentObservation struct {
	ServiceID      string
	State          payment.State
	Reason         string
	Amount         money.Amount
	JournalEntries int64
	Settlements    int64
}

type Observation struct {
	Budget   Budget
	Payments []PaymentObservation
	Audit    map[string]int
}

type Service struct {
	backend Backend
	buyer   Buyer
	clock   clock.Clock
	rand    io.Reader
	timeout *timeoutScenario

	operation sync.Mutex
	current   atomic.Pointer[string]
}

// New returns a disabled service (nil) unless the sandbox's DEMO_MODE flag is enabled.
func New(enabled bool, backend Backend, buyer Buyer, clk clock.Clock, random io.Reader) (*Service, error) {
	if !enabled {
		return nil, nil
	}
	if backend == nil || buyer == nil || clk == nil || random == nil {
		return nil, errors.New("demo: backend, buyer, clock and randomness are required")
	}
	return &Service{backend: backend, buyer: buyer, clock: clk, rand: random}, nil
}

// Reset pauses the previous demo agent and creates an isolated, normally funded agent.
func (s *Service) Reset(ctx context.Context) (ResetResult, error) {
	if !s.operation.TryLock() {
		return ResetResult{}, ErrInProgress
	}
	defer s.operation.Unlock()
	id, err := ids.NewV7(s.clock.Now(), s.rand)
	if err != nil {
		return ResetResult{}, err
	}
	result, _, err := s.reset(ctx, id, resetBudget)
	return result, err
}

func (s *Service) reset(ctx context.Context, id string, amount money.Amount) (ResetResult, agent.Created, error) {
	prev := s.current.Load()
	var previousID string
	if prev != nil {
		previousID = *prev
	}
	created, err := s.backend.Reset(ctx, "demo-"+id, previousID, amount)
	if err != nil {
		return ResetResult{}, agent.Created{}, err
	}
	agentID := created.Agent.ID
	s.current.Store(&agentID)
	return ResetResult{
		Agent:  Identity{ID: created.Agent.ID, Name: created.Agent.Name, Status: created.Agent.Status},
		Budget: Budget{Limit: amount, Available: amount},
		Policy: PolicyView{PerTxMax: perPurchaseMax, DailyLimit: dailyLimit}, PreviousAgentID: prev,
	}, created, nil
}

// Run executes a sandbox scenario. Failed checks are returned as data.
func (s *Service) Run(ctx context.Context, name string) (Run, error) {
	p, ok := plan(name)
	if !ok || (name == SettlementTimeout && s.timeout == nil) {
		return Run{}, ErrScenario
	}
	if !s.operation.TryLock() {
		return Run{}, ErrInProgress
	}
	defer s.operation.Unlock()
	start := s.clock.Now().UTC()
	id, err := ids.NewV7(start, s.rand)
	if err != nil {
		return Run{}, err
	}
	reset, created, err := s.reset(ctx, id, p.funding)
	if err != nil {
		return Run{}, err
	}
	run := Run{
		ID: id, Scenario: name, AgentID: reset.Agent.ID, StartedAt: start,
		Steps: []Step{{N: 1, Action: "reset", Detail: reset.Agent.Name + ": funded " + p.funding.String() + " units", Result: "ok"}},
	}
	matches := 0
	observed := make(map[string]string)
	if name == SettlementTimeout {
		if err := s.runTimeout(ctx, &run, created, observed); err != nil {
			return Run{}, err
		}
	}
	for _, b := range p.batches {
		n := len(run.Steps) + 1
		prefix := "demo:" + id + ":" + strconv.Itoa(n)
		results := s.batch(ctx, created.APIKey, prefix, b)
		step, matched := summarize(name, n, b, results)
		run.Steps = append(run.Steps, step)
		matches += matched
		if b.sameKey {
			identical, replayed := sameResponse(results)
			observed["identical_successful_responses"], observed["replay_header"] = strconv.FormatBool(identical), strconv.FormatBool(replayed)
		}
	}
	observed["matches_purchase_contract"] = strconv.Itoa(matches)
	state, err := s.backend.Observe(ctx, reset.Agent.ID)
	if err != nil {
		return Run{}, err
	}
	recordObservations(state, observed)
	expected := append(p.expected, Expectation{"limit", p.funding.String(), "INV-3"})
	run.Checks = Compare(expectBudgetAndAudit(expected), observed)
	run.Passed = true
	for _, check := range run.Checks {
		run.Passed = run.Passed && check.Passed
	}
	run.FinishedAt = s.clock.Now().UTC()
	return run, nil
}

func (s *Service) batch(ctx context.Context, key agent.APIKey, prefix string, b batch) []PurchaseResult {
	buy := func(k string) PurchaseResult {
		outcome, err := s.buyer.Purchase(ctx, key, k, b.serviceID)
		if err != nil {
			return PurchaseResult{Code: "purchase_transport_error"}
		}
		return outcome
	}
	if b.count == 1 {
		return []PurchaseResult{buy(prefix)}
	}
	results := make([]PurchaseResult, b.count)
	var wg sync.WaitGroup
	for i := range results {
		k := prefix
		if !b.sameKey {
			k += ":" + strconv.Itoa(i+1)
		}
		wg.Go(func() { results[i] = buy(k) })
	}
	wg.Wait()
	if b.sameKey {
		results = append(results, buy(prefix))
	}
	return results
}

func summarize(name string, n int, b batch, results []PurchaseResult) (Step, int) {
	status := map[string]int{"settled": 0, "policy_denied": 0, "insufficient_budget": 0, "in_progress": 0, "other": 0}
	for _, got := range results {
		switch {
		case got.settled():
			status["settled"]++
		case got.Status == http.StatusUnprocessableEntity && got.Code == httpapi.CodePolicyDenied && got.Reason == "per_tx_max" && got.PaymentID != "":
			status["policy_denied"]++
		case got.Status == http.StatusUnprocessableEntity && got.Code == httpapi.CodeInsufficientBudget && got.PaymentID != "":
			status["insufficient_budget"]++
		case got.Status == http.StatusConflict && got.Code == httpapi.CodeRequestInProgress:
			status["in_progress"]++
		default:
			status["other"]++
		}
	}
	step := Step{N: n, Action: "purchase", Detail: b.label, Result: status}
	if b.count > 1 {
		step.Action, step.Detail = "purchase_parallel", fmt.Sprintf("%d × %s", b.count, b.label)
	}
	switch name {
	case ResearchAgent:
		if b.serviceID == premiumID {
			return step, status["policy_denied"]
		}
		return step, status["settled"]
	case DuplicateRetry:
		return step, status["settled"] + status["in_progress"]
	default:
		return step, status["settled"] + status["insufficient_budget"]
	}
}

func sameResponse(results []PurchaseResult) (identical, replayed bool) {
	last := results[len(results)-1]
	if !last.settled() {
		return false, false
	}
	seen := false
	for _, got := range results[:len(results)-1] {
		if got.settled() {
			seen = true
			if got.PaymentID != last.PaymentID || got.Digest != last.Digest {
				return false, last.Replayed
			}
		}
	}
	return seen, last.Replayed
}

func recordObservations(o Observation, actual map[string]string) {
	var settled, denied, insufficient, matching int
	var entries, settlements int64
	researchAmounts := map[string]money.Amount{marketDataID: 50000, newsID: 20000, sentimentID: 150000}
	seen := make(map[string]bool)
	for _, p := range o.Payments {
		settlements += p.Settlements
		switch p.State {
		case payment.StateSettled:
			settled++
			if amount, ok := researchAmounts[p.ServiceID]; ok && amount == p.Amount && !seen[p.ServiceID] && p.Settlements == 1 {
				matching++
				seen[p.ServiceID] = true
			}
		case payment.StateDenied:
			denied++
			entries += p.JournalEntries
			switch {
			case p.Reason == "insufficient_budget":
				insufficient++
			case p.Reason == "per_tx_max" && p.ServiceID == premiumID && p.Amount == 800000 && !seen[p.ServiceID]:
				matching++
				seen[p.ServiceID] = true
			}
		}
	}
	actual["settled_count"], actual["denied_count"] = strconv.Itoa(settled), strconv.Itoa(denied)
	actual["insufficient_budget"], actual["matching_research_payments"] = strconv.Itoa(insufficient), strconv.Itoa(matching)
	actual["denied_journal_entries"] = strconv.FormatInt(entries, 10)
	actual["settlement_entries"] = strconv.FormatInt(settlements, 10)
	actual["payment_rows"] = strconv.Itoa(len(o.Payments))
	actual["limit"] = o.Budget.Limit.String()
	actual["spent"], actual["reserved"], actual["available"] = o.Budget.Spent.String(), o.Budget.Reserved.String(), o.Budget.Available.String()
	for i := 1; i <= 6; i++ {
		invariant := "INV-" + strconv.Itoa(i)
		actual["audit_"+invariant] = strconv.Itoa(o.Audit[invariant])
	}
}

// WithDemoBurst wraps the ordinary per-agent limiter. Only the current demo agent
// gets a burst of at least 100, with the original refill rate and limiter backend.
func (s *Service) WithDemoBurst(next ratelimit.Limiter) ratelimit.Limiter {
	if s == nil || next == nil {
		return next
	}
	return demoLimiter{service: s, next: next}
}

type demoLimiter struct {
	service *Service
	next    ratelimit.Limiter
}

func (d demoLimiter) Allow(ctx context.Context, id string, at time.Time, limits ratelimit.Limits) (ratelimit.Decision, error) {
	if current := d.service.current.Load(); current != nil && *current == id {
		limits.Burst = max(limits.Burst, 100)
	}
	return d.next.Allow(ctx, id, at, limits)
}
