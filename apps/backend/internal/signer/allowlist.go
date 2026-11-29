package signer

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/evm"
)

// ErrNotAllowlisted is returned when a request is for another network, token or EIP-712 domain.
var ErrNotAllowlisted = errors.New("signing request outside the allowlist")

// CheckAllowlist is the D-21 signing allowlist: network eip155:84532, asset Base Sepolia USDC, and the exact
// EIP-712 domain (name "USDC", version "2", chain 84532, verifyingContract = that USDC). The seller supplies
// these values in its 402, so without this check a malicious seller could make us sign for another token.
func CheckAllowlist(req Request) error {
	want := evm.BaseSepoliaUSDCDomain()
	switch {
	case req.Network != evm.BaseSepoliaNetwork:
		return fmt.Errorf("%w: network %q", ErrNotAllowlisted, clip(req.Network))
	case req.Asset != common.HexToAddress(evm.BaseSepoliaUSDC):
		return fmt.Errorf("%w: asset %s", ErrNotAllowlisted, req.Asset.Hex())
	case req.Domain.Name != want.Name:
		return fmt.Errorf("%w: domain name %q", ErrNotAllowlisted, clip(req.Domain.Name))
	case req.Domain.Version != want.Version:
		return fmt.Errorf("%w: domain version %q", ErrNotAllowlisted, clip(req.Domain.Version))
	case req.Domain.ChainID != want.ChainID:
		return fmt.Errorf("%w: domain chain id %d", ErrNotAllowlisted, req.Domain.ChainID)
	case req.Domain.VerifyingContract != want.VerifyingContract:
		return fmt.Errorf("%w: domain contract %s", ErrNotAllowlisted, req.Domain.VerifyingContract.Hex())
	}
	return nil
}

// maxLoggedString caps seller-supplied strings in errors, which the signer also logs at WARN.
const maxLoggedString = 64

// clip shortens a seller-supplied string so a hostile 402 cannot flood the logs.
func clip(s string) string {
	if len(s) <= maxLoggedString {
		return s
	}
	return s[:maxLoggedString] + "…"
}
