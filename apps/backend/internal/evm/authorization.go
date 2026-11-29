package evm

import (
	"errors"
	"fmt"
	"math/big"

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
