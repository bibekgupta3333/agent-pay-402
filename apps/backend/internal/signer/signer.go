package signer

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

// Errors returned by signers. They never wrap anything that could contain key material.
var (
	ErrKeyNotFound  = errors.New("signing key not found")
	ErrKeyExists    = errors.New("signing key already exists")
	ErrBadMasterKey = errors.New("master key must be 32 bytes")
	ErrDecrypt      = errors.New("decrypt signing key")
	ErrWrongPayer   = errors.New("authorization is not from this agent's wallet")
	ErrEmptyAgentID = errors.New("empty agent id")
)

// Request is everything needed to sign one x402 exact/EVM payment. The signer computes the EIP-712 digest
// itself from these fields, so it can enforce the allowlist (D-21); it never signs an opaque hash.
type Request struct {
	Network       string         // CAIP-2, from the seller's PaymentRequirements
	Asset         common.Address // token contract, from the seller's PaymentRequirements
	Domain        evm.Domain     // EIP-712 domain built from extra.name/version, chain id and asset
	Authorization evm.Authorization
}

// Signer holds one wallet per agent and signs EIP-3009 authorizations with it (D-21).
// Agents never see private keys.
type Signer interface {
	Address(ctx context.Context, agentID string) (common.Address, error)
	SignAuthorization(ctx context.Context, agentID string, req Request) ([]byte, error)
}
