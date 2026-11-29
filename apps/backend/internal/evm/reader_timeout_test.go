package evm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// hangingRPC never answers; it returns when the call's context ends and records whether it had a deadline.
type hangingRPC struct{ hadDeadline bool }

func (h *hangingRPC) CallContext(ctx context.Context, _ any, _ string, _ ...any) error {
	_, h.hadDeadline = ctx.Deadline()
	<-ctx.Done()
	return ctx.Err()
}

func TestRPCDomainReaderTimesOut(t *testing.T) {
	h := &hangingRPC{}
	// t.Context has no deadline, so only the reader's per-call timeout can end the call.
	_, err := NewRPCDomainReader(h, 10*time.Millisecond).ReadDomain(t.Context(), BaseSepoliaUSDCDomain())
	if !errors.Is(err, context.DeadlineExceeded) || !h.hadDeadline {
		t.Fatalf("err = %v, deadline %v; want DeadlineExceeded from the per-call timeout", err, h.hadDeadline)
	}
	if r := NewRPCDomainReader(h, 0); r.timeout != DefaultRPCTimeout {
		t.Fatalf("default timeout = %v, want %v", r.timeout, DefaultRPCTimeout)
	}
}

// gatedReader blocks reads of `slow` until release is closed; other tokens return at once.
type gatedReader struct {
	slow    common.Address
	entered chan struct{}
	release chan struct{}
}

func (g *gatedReader) ReadDomain(ctx context.Context, want Domain) (Domain, error) {
	if want.VerifyingContract == g.slow {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
			return Domain{}, ctx.Err()
		}
	}
	return want, nil
}

func TestCachedDomainReaderDoesNotHoldLockDuringRPC(t *testing.T) {
	slow, fast := BaseSepoliaUSDCDomain(), BaseSepoliaUSDCDomain()
	slow.VerifyingContract, fast.VerifyingContract = common.HexToAddress("0x01"), common.HexToAddress("0x02")
	g := &gatedReader{slow: slow.VerifyingContract, entered: make(chan struct{}), release: make(chan struct{})}
	c := NewCachedDomainReader(g)

	slowDone := make(chan error, 1)
	go func() { _, err := c.ReadDomain(t.Context(), slow); slowDone <- err }()
	<-g.entered // the slow read is now inside the RPC

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	fastDone := make(chan error, 1)
	go func() { _, err := c.ReadDomain(ctx, fast); fastDone <- err }()
	select {
	case err := <-fastDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("second token blocked behind an in-flight RPC: lock held across the call")
	}
	close(g.release)
	if err := <-slowDone; err != nil {
		t.Fatal(err)
	}
}
