package evm

import (
	"context"
	"fmt"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

// DomainReader reads a token's EIP-712 domain from the chain.
type DomainReader interface {
	ReadDomain(ctx context.Context, token common.Address) (Domain, error)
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

// RPCDomainReader reads name(), version() and the chain id over JSON-RPC.
type RPCDomainReader struct {
	rpc RPCCaller
}

// NewRPCDomainReader returns a reader backed by rpc.
func NewRPCDomainReader(rpc RPCCaller) *RPCDomainReader { return &RPCDomainReader{rpc: rpc} }

// ReadDomain calls name() and version() on token and eth_chainId on the node.
func (r *RPCDomainReader) ReadDomain(ctx context.Context, token common.Address) (Domain, error) {
	var chainID hexutil.Uint64
	if err := r.rpc.CallContext(ctx, &chainID, "eth_chainId"); err != nil {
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
	d := Domain{Name: name, Version: version, ChainID: uint64(chainID), VerifyingContract: token}
	if err := d.Validate(); err != nil {
		return Domain{}, err
	}
	return d, nil
}

// callString calls a no-argument view function that returns a single string.
func (r *RPCDomainReader) callString(ctx context.Context, token common.Address, sig string) (string, error) {
	var out hexutil.Bytes
	args := callArgs{To: token, Data: crypto.Keccak256([]byte(sig))[:4]}
	if err := r.rpc.CallContext(ctx, &out, "eth_call", args, "latest"); err != nil {
		return "", fmt.Errorf("call %s: %w", sig, err)
	}
	s, err := DecodeString(out)
	if err != nil {
		return "", fmt.Errorf("decode %s: %w", sig, err)
	}
	return s, nil
}

// CachedDomainReader reads each token's domain once and caches it. Failed reads are not cached.
type CachedDomainReader struct {
	next  DomainReader
	mu    sync.Mutex
	cache map[common.Address]Domain
}

// NewCachedDomainReader wraps next with a per-token cache.
func NewCachedDomainReader(next DomainReader) *CachedDomainReader {
	return &CachedDomainReader{next: next, cache: make(map[common.Address]Domain)}
}

// ReadDomain returns the cached domain for token, reading it through next on first use.
func (c *CachedDomainReader) ReadDomain(ctx context.Context, token common.Address) (Domain, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.cache[token]; ok {
		return d, nil
	}
	d, err := c.next.ReadDomain(ctx, token)
	if err != nil {
		return Domain{}, err
	}
	c.cache[token] = d
	return d, nil
}
