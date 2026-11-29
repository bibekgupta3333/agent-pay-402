package evm

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// ErrDomainMismatch is returned when the domain read from the chain differs from the one we expect.
var ErrDomainMismatch = errors.New("on-chain EIP-712 domain mismatch")

// DomainReader reads a token's EIP-712 domain from the chain and confirms it equals want. The token is
// want.VerifyingContract. On mismatch it returns ErrDomainMismatch and nothing is cached.
type DomainReader interface {
	ReadDomain(ctx context.Context, want Domain) (Domain, error)
}

// RPCCaller is the JSON-RPC call we need; *rpc.Client from go-ethereum satisfies it. Keeping it this narrow means
// evm imports neither ethclient nor the root go-ethereum package (and their KZG/consensus dependencies).
type RPCCaller interface {
	CallContext(ctx context.Context, result any, method string, args ...any) error
}

// callArgs is the eth_call transaction object. "data" is accepted by every node and provider.
type callArgs struct {
	To   common.Address `json:"to"`
	Data hexutil.Bytes  `json:"data"`
}

// DefaultRPCTimeout bounds each JSON-RPC call when NewRPCDomainReader is given no timeout.
const DefaultRPCTimeout = 5 * time.Second

// RPCDomainReader reads name(), version() and the chain id over JSON-RPC. Each call has its own timeout,
// so a hung node fails the read instead of blocking the caller.
type RPCDomainReader struct {
	rpc     RPCCaller
	timeout time.Duration
}

// NewRPCDomainReader returns a reader backed by rpc. timeout <= 0 means DefaultRPCTimeout.
func NewRPCDomainReader(rpc RPCCaller, timeout time.Duration) *RPCDomainReader {
	if timeout <= 0 {
		timeout = DefaultRPCTimeout
	}
	return &RPCDomainReader{rpc: rpc, timeout: timeout}
}

// call runs one JSON-RPC call under the per-call timeout.
func (r *RPCDomainReader) call(ctx context.Context, result any, method string, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.rpc.CallContext(ctx, result, method, args...)
}

// ReadDomain calls eth_chainId on the node and name()/version() on want.VerifyingContract, and checks that
// all three equal want (D-21: e.g. "USDC", not mainnet's "USD Coin"; chain 84532, not 8453).
func (r *RPCDomainReader) ReadDomain(ctx context.Context, want Domain) (Domain, error) {
	if err := want.Validate(); err != nil {
		return Domain{}, err
	}
	token := want.VerifyingContract
	var chainID hexutil.Uint64
	if err := r.call(ctx, &chainID, "eth_chainId"); err != nil {
		return Domain{}, fmt.Errorf("read chain id: %w", err)
	}
	name, err := r.callString(ctx, token, "name()")
	if err != nil {
		return Domain{}, err
	}
	version, err := r.callString(ctx, token, "version()")
	if err != nil {
		return Domain{}, err
	}
	got := Domain{Name: name, Version: version, ChainID: uint64(chainID), VerifyingContract: token}
	if got != want {
		return Domain{}, fmt.Errorf("%w: chain has name %q version %q chain id %d, want %q %q %d", ErrDomainMismatch,
			clip(got.Name), clip(got.Version), got.ChainID, want.Name, want.Version, want.ChainID)
	}
	return got, nil
}

// callString calls a no-argument view function that returns a single string.
func (r *RPCDomainReader) callString(ctx context.Context, token common.Address, sig string) (string, error) {
	var out hexutil.Bytes
	args := callArgs{To: token, Data: crypto.Keccak256([]byte(sig))[:4]}
	if err := r.call(ctx, &out, "eth_call", args, "latest"); err != nil {
		return "", fmt.Errorf("call %s: %w", sig, err)
	}
	s, err := DecodeString(out)
	if err != nil {
		return "", fmt.Errorf("decode %s: %w", sig, err)
	}
	return s, nil
}

// CachedDomainReader confirms each expected domain once and caches it. Failed or mismatched reads are not cached.
type CachedDomainReader struct {
	next  DomainReader
	mu    sync.Mutex
	cache map[Domain]Domain
}

// NewCachedDomainReader wraps next with a cache keyed by the expected domain.
func NewCachedDomainReader(next DomainReader) *CachedDomainReader {
	return &CachedDomainReader{next: next, cache: make(map[Domain]Domain)}
}

// ReadDomain returns the cached confirmation of want, reading it through next on first use. The lock is never
// held across the RPC: concurrent first reads may both hit the node, and the first result stored wins.
func (c *CachedDomainReader) ReadDomain(ctx context.Context, want Domain) (Domain, error) {
	if d, ok := c.cached(want); ok {
		return d, nil
	}
	d, err := c.next.ReadDomain(ctx, want)
	if err != nil {
		return Domain{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if prev, ok := c.cache[want]; ok {
		return prev, nil
	}
	c.cache[want] = d
	return d, nil
}

func (c *CachedDomainReader) cached(want Domain) (Domain, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.cache[want]
	return d, ok
}

// maxLoggedString caps untrusted strings (from a node or a seller) in errors and logs.
const maxLoggedString = 64

// clip shortens an untrusted string for an error message.
func clip(s string) string {
	if len(s) <= maxLoggedString {
		return s
	}
	return s[:maxLoggedString] + "…"
}
