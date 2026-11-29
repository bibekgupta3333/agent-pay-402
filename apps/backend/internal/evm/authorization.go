package evm

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

// ErrInvalidAuthorization is returned for an authorization that cannot be hashed or signed.
var ErrInvalidAuthorization = errors.New("invalid EIP-3009 authorization")

// Authorization is an EIP-3009 TransferWithAuthorization message.
// ValidAfter and ValidBefore are Unix seconds, as the contract compares them with block.timestamp.
type Authorization struct {
	From        common.Address
	To          common.Address
	Value       money.Amount // D-08: atomic USDC units, never a float
	ValidAfter  int64
	ValidBefore int64
	Nonce       [32]byte // D-16: random, generated once per payment, reused on every retry
}

// StructHash returns keccak256(typeHash ‖ abi.encode(from, to, value, validAfter, validBefore, nonce)).
func (a Authorization) StructHash() (common.Hash, error) {
	if a.Value < 0 || a.ValidAfter < 0 || a.ValidBefore < 0 {
		return common.Hash{}, fmt.Errorf("%w: negative uint256 field", ErrInvalidAuthorization)
	}
	return crypto.Keccak256Hash(
		crypto.Keccak256([]byte(transferWithAuthorizationType)),
		common.LeftPadBytes(a.From.Bytes(), 32),
		common.LeftPadBytes(a.To.Bytes(), 32),
		word(big.NewInt(int64(a.Value))),
		word(big.NewInt(a.ValidAfter)),
		word(big.NewInt(a.ValidBefore)),
		a.Nonce[:],
	), nil
}

// TypedDataHash returns the EIP-712 digest that the payer signs:
// keccak256(0x19 0x01 ‖ domainSeparator ‖ structHash).
func TypedDataHash(d Domain, a Authorization) (common.Hash, error) {
	sep, err := d.Separator()
	if err != nil {
		return common.Hash{}, err
	}
	sh, err := a.StructHash()
	if err != nil {
		return common.Hash{}, err
	}
	return crypto.Keccak256Hash([]byte{0x19, 0x01}, sep[:], sh[:]), nil
}

// BuildAuthorization validates the terms of a payment and returns its EIP-3009 authorization. It is pure:
// the caller supplies the window (D-19, from its clock) and the nonce (D-16, from NewNonce, stored before signing).
func BuildAuthorization(
	from, to common.Address, value money.Amount, validAfter, validBefore time.Time, nonce [32]byte,
) (Authorization, error) {
	a := Authorization{
		From: from, To: to, Value: value,
		ValidAfter: validAfter.Unix(), ValidBefore: validBefore.Unix(),
		Nonce: nonce,
	}
	if err := a.Validate(); err != nil {
		return Authorization{}, err
	}
	return a, nil
}

// Validate reports whether the authorization is fit to sign: non-zero and distinct from/to, a positive value,
// a non-empty window starting at or after the epoch, and a non-zero nonce. Signers call it on every request,
// since an Authorization can be built without BuildAuthorization.
func (a Authorization) Validate() error {
	switch {
	case a.From == (common.Address{}):
		return fmt.Errorf("%w: zero from address", ErrInvalidAuthorization)
	case a.To == (common.Address{}):
		return fmt.Errorf("%w: zero to address", ErrInvalidAuthorization)
	case a.From == a.To:
		return fmt.Errorf("%w: from equals to", ErrInvalidAuthorization)
	case !a.Value.IsPositive():
		return fmt.Errorf("%w: value %s is not positive", ErrInvalidAuthorization, a.Value)
	case a.ValidAfter < 0:
		return fmt.Errorf("%w: validAfter before the epoch", ErrInvalidAuthorization)
	case a.ValidBefore <= a.ValidAfter:
		return fmt.Errorf("%w: validBefore must be after validAfter", ErrInvalidAuthorization)
	case a.Nonce == [32]byte{}:
		return fmt.Errorf("%w: zero nonce", ErrInvalidAuthorization)
	}
	return nil
}

// NewRandomNonce returns a fresh nonce from crypto/rand. Production callers use this; tests use NewNonce.
func NewRandomNonce() ([32]byte, error) { return NewNonce(rand.Reader) }

// NewNonce reads a 32-byte EIP-3009 nonce from r (crypto/rand.Reader in production, D-16).
// An all-zero result means a broken source and is refused.
func NewNonce(r io.Reader) ([32]byte, error) {
	var n [32]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return [32]byte{}, fmt.Errorf("read nonce: %w", err)
	}
	if n == [32]byte{} {
		return [32]byte{}, fmt.Errorf("%w: all-zero nonce from random source", ErrInvalidAuthorization)
	}
	return n, nil
}
