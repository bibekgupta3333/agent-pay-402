package evm

import (
	"context"
	"fmt"
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// DomainReader reads a token's EIP-712 domain from the chain.
type DomainReader interface {
	ReadDomain(ctx context.Context, token common.Address) (Domain, error)
}

// ContractCaller is the slice of *ethclient.Client that RPCDomainReader needs.
type ContractCaller interface {
	CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error)
	ChainID(ctx context.Context) (*big.Int, error)
}

// RPCDomainReader reads name(), version() and the chain id over JSON-RPC. Pass an *ethclient.Client.
type RPCDomainReader struct {
	rpc ContractCaller
}

// NewRPCDomainReader returns a reader backed by rpc.
func NewRPCDomainReader(rpc ContractCaller) *RPCDomainReader { return &RPCDomainReader{rpc: rpc} }

// ReadDomain calls name() and version() on token and eth_chainId on the node.
func (r *RPCDomainReader) ReadDomain(ctx context.Context, token common.Address) (Domain, error) {
	chainID, err := r.rpc.ChainID(ctx)
	if err != nil {
		return Domain{}, fmt.Errorf("read chain id: %w", err)
	}
	if !chainID.IsUint64() {
		return Domain{}, fmt.Errorf("%w: chain id %s out of range", ErrInvalidDomain, chainID)
	}
	name, err := r.callString(ctx, token, "name()")
	if err != nil {
		return Domain{}, err
	}
	version, err := r.callString(ctx, token, "version()")
	if err != nil {
		return Domain{}, err
	}
	d := Domain{Name: name, Version: version, ChainID: chainID.Uint64(), VerifyingContract: token}
	if err := d.Validate(); err != nil {
		return Domain{}, err
	}
	return d, nil
}

// callString calls a no-argument view function that returns a single string.
func (r *RPCDomainReader) callString(ctx context.Context, token common.Address, sig string) (string, error) {
	out, err := r.rpc.CallContract(ctx, ethereum.CallMsg{To: &token, Data: crypto.Keccak256([]byte(sig))[:4]}, nil)
	if err != nil {
		return "", fmt.Errorf("call %s: %w", sig, err)
	}
	s, err := DecodeString(out)
	if err != nil {
		return "", fmt.Errorf("decode %s: %w", sig, err)
	}
	return s, nil
}

// DecodeString ABI-decodes a single string return value.
func DecodeString(data []byte) (string, error) {
	t, err := abi.NewType("string", "", nil)
	if err != nil {
		return "", fmt.Errorf("abi string type: %w", err)
	}
	vals, err := abi.Arguments{{Type: t}}.Unpack(data)
	if err != nil {
		return "", fmt.Errorf("unpack string: %w", err)
	}
	s, ok := vals[0].(string)
	if !ok {
		return "", fmt.Errorf("unpack string: got %T", vals[0])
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
