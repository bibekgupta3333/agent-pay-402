package purchase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/budget"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/clock"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/payment"
)

type stageTrace struct {
	FinancialStore
	log             []string
	reserveErr      error
	submissionBlock *uint64
}

func (s *stageTrace) record(step string, row FinancialRecord) FinancialRecord {
	s.log = append(s.log, step)
	return row
}

func (s *stageTrace) ReservePayment(_ context.Context, row FinancialRecord) (FinancialRecord, error) {
	if s.reserveErr != nil {
		return FinancialRecord{}, s.reserveErr
	}
	row.State = State(payment.StateReserved)
	return s.record("reserve committed", row), nil
}

func (s *stageTrace) SavePreparation(_ context.Context, row FinancialRecord, prep PreparedAuthorization) (FinancialRecord, error) {
	row.Prepared = &prep
	return s.record("nonce committed", row), nil
}

func (s *stageTrace) SaveSignature(_ context.Context, row FinancialRecord, header string) (FinancialRecord, error) {
	row.State, row.Signed = State(payment.StateSigned), header
	return s.record("signature committed", row), nil
}

func (s *stageTrace) MarkSubmitted(_ context.Context, row FinancialRecord, _, _ string) (FinancialRecord, error) {
	row.State = State(payment.StateSubmitted)
	s.submissionBlock = row.SubmissionBlock
	return s.record("submission committed", row), nil
}

func (s *stageTrace) FinishPayment(ctx context.Context, row FinancialRecord, event payment.Event, _ Outcome, _, _ string) (FinancialRecord, error) {
	if err := ctx.Err(); err != nil {
		return FinancialRecord{}, err
	}
	next, err := payment.Next(payment.State(row.State), event)
	row.State = State(next)
	return s.record(string(event), row), err
}

type gatewayTrace struct {
	store        *stageTrace
	signature    string
	preparation  PreparedAuthorization
	prepareErr   error
	signErr      error
	preflightErr error
	submitErr    error
	onSubmit     func()
}

func (g *gatewayTrace) Prepare(context.Context, Payment, json.RawMessage) (PreparedAuthorization, error) {
	g.store.log = append(g.store.log, "prepare")
	return g.preparation, g.prepareErr
}

func (g *gatewayTrace) Sign(context.Context, Payment, PreparedAuthorization) (string, error) {
	g.store.log = append(g.store.log, "sign")
	return "original-authorization", g.signErr
}

func (g *gatewayTrace) PrepareSubmission(_ context.Context, _ Payment, _ json.RawMessage, signature string) (func() (Outcome, error), error) {
	g.store.log = append(g.store.log, "preflight")
	if g.preflightErr != nil {
		return nil, g.preflightErr
	}
	return func() (Outcome, error) {
		g.store.log = append(g.store.log, "submit")
		g.signature = signature
		if g.onSubmit != nil {
			g.onSubmit()
		}
		return Outcome{State: StateSettled}, g.submitErr
	}, nil
}

func TestCommitBeforeSideEffect(t *testing.T) {
	store := &stageTrace{}
	gateway := &gatewayTrace{
		store: store, preparation: PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}},
	}
	now := time.Unix(1000, 0)
	service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(now)}
	row := FinancialRecord{Payment: Payment{State: State(payment.StateCreated)}}
	got, err := service.advance(t.Context(), row, "key", "lease")
	if err != nil || got.State != StateSettled {
		t.Fatalf("state=%s, err=%v", got.State, err)
	}
	want := []string{"reserve committed", "prepare", "nonce committed", "sign", "signature committed", "preflight", "submission committed", "submit", "settle_ok"}
	if !slices.Equal(store.log, want) {
		t.Fatalf("steps=%v, want %v", store.log, want)
	}
}

func TestRetryReusesAuthorization(t *testing.T) {
	store := &stageTrace{}
	gateway := &gatewayTrace{store: store}
	service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(time.Unix(1000, 0))}
	service.SetSubmissionBlockReader(func(context.Context) (uint64, error) {
		store.log = append(store.log, "read submission block")
		return 41, nil
	})
	row := FinancialRecord{
		Payment: Payment{State: State(payment.StateSigned)}, Signed: "persisted-authorization",
		Prepared: &PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}},
	}
	got, err := service.advance(t.Context(), row, "key", "lease")
	if err != nil || got.State != StateSettled || gateway.signature != row.Signed {
		t.Fatalf("state=%s, err=%v, authorization reused=%t", got.State, err, gateway.signature == row.Signed)
	}
	want := []string{"preflight", "read submission block", "submission committed", "submit", "settle_ok"}
	if store.submissionBlock == nil || *store.submissionBlock != 41 {
		t.Fatalf("submission block was not captured with the send fence: %v", store.submissionBlock)
	}
	if !slices.Equal(store.log, want) {
		t.Fatalf("steps=%v, want %v", store.log, want)
	}
}

func TestSubmissionBlockReadFailurePreventsSend(t *testing.T) {
	store := &stageTrace{}
	gateway := &gatewayTrace{store: store}
	service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(time.Unix(1000, 0))}
	unavailable := errors.New("chain RPC unavailable")
	service.SetSubmissionBlockReader(func(context.Context) (uint64, error) { return 0, unavailable })
	row := FinancialRecord{
		Payment: Payment{State: State(payment.StateSigned)}, Signed: "persisted-authorization",
		Prepared: &PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}},
	}
	_, err := service.advance(t.Context(), row, "key", "lease")
	if !errors.Is(err, unavailable) || !slices.Equal(store.log, []string{"preflight"}) {
		t.Fatalf("block read failure: steps=%v err=%v", store.log, err)
	}
}

func TestSubmitTimeoutBecomesUnknown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := &stageTrace{}
	gateway := &gatewayTrace{store: store, submitErr: context.DeadlineExceeded, onSubmit: cancel}
	service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(time.Unix(1000, 0))}
	row := FinancialRecord{
		Payment: Payment{State: State(payment.StateSigned)}, Signed: "persisted-authorization",
		Prepared: &PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}},
	}
	got, err := service.advance(ctx, row, "key", "lease")
	if err != nil || got.State != StateUnknown {
		t.Fatalf("state=%s, err=%v", got.State, err)
	}
}

func TestInsufficientBudgetRecordsDenial(t *testing.T) {
	store := &stageTrace{reserveErr: budget.ErrInsufficientBudget}
	service := &FinancialService{store: store}
	row := FinancialRecord{Payment: Payment{State: State(payment.StateCreated)}}
	got, err := service.advance(t.Context(), row, "key", "lease")
	if err != nil || got.State != StateDenied || !slices.Equal(store.log, []string{"insufficient_budget"}) {
		t.Fatalf("state=%s, err=%v, steps=%v", got.State, err, store.log)
	}
}

func TestSubmissionPreflightFailureDoesNotCommitSubmitted(t *testing.T) {
	temporaryErr := errors.New("catalog temporarily unavailable")
	permanentErr := permanentPurchaseError(errors.New("invalid stored signature"))
	for _, tc := range []struct {
		name string
		err  error
		want []string
	}{
		{"temporary", temporaryErr, []string{"preflight"}},
		{"permanent", permanentErr, []string{"preflight", "abandon"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &stageTrace{}
			gateway := &gatewayTrace{store: store, preflightErr: tc.err}
			service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(time.Unix(1000, 0))}
			signed := FinancialRecord{
				Payment: Payment{State: State(payment.StateSigned)}, Signed: "persisted-authorization",
				Prepared: &PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}},
			}
			got, err := service.advance(t.Context(), signed, "key", "lease")
			if tc.err == permanentErr {
				if err != nil || got.State != StateFailed {
					t.Fatalf("permanent preflight: state=%s err=%v", got.State, err)
				}
			} else if !errors.Is(err, tc.err) {
				t.Fatalf("temporary preflight error = %v, want %v", err, tc.err)
			}
			if !slices.Equal(store.log, tc.want) {
				t.Fatalf("steps = %v, want %v", store.log, tc.want)
			}
		})
	}
}

func TestReservedStageFailuresRemainRecoverable(t *testing.T) {
	temporaryDB := &pgconn.PgError{Code: "08006", Message: "connection failure"}
	for _, tc := range []struct {
		name  string
		stage string
		err   error
	}{
		{"prepare timeout", "prepare", fmt.Errorf("gateway probe: %w", context.DeadlineExceeded)},
		{"prepare unavailable", "prepare", errors.New("gateway returned 503")},
		{"sign canceled", "sign", fmt.Errorf("signer: %w", context.Canceled)},
		{"sign database unavailable", "sign", fmt.Errorf("load key: %w", temporaryDB)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &stageTrace{}
			gateway := &gatewayTrace{store: store}
			service := &FinancialService{store: store, gateway: gateway, clock: clock.NewFake(time.Unix(1000, 0))}
			reserved := FinancialRecord{Payment: Payment{State: State(payment.StateReserved)}}
			if tc.stage == "prepare" {
				gateway.prepareErr = tc.err
			} else {
				reserved.Prepared = &PreparedAuthorization{Authorization: evm.Authorization{ValidBefore: 1120}}
				gateway.signErr = tc.err
			}
			_, err := service.advance(t.Context(), reserved, "key", "lease")
			if !errors.Is(err, tc.err) || !slices.Equal(store.log, []string{tc.stage}) {
				t.Fatalf("steps=%v err=%v, want only %s and %v", store.log, err, tc.stage, tc.err)
			}
		})
	}
}
