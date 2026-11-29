package evm

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// Base Sepolia USDC constants (D-06, D-21). The signer's allowlist compares against these and nothing else.
const (
	// BaseSepoliaNetwork is the CAIP-2 id of Base Sepolia, the only network we sign for.
	BaseSepoliaNetwork = "eip155:84532"
	// BaseSepoliaChainID is the EIP-155 chain id of Base Sepolia.
	BaseSepoliaChainID uint64 = 84532
	// BaseSepoliaUSDC is the USDC (FiatTokenV2) proxy on Base Sepolia.
	BaseSepoliaUSDC = "0x036CbD53842c5426634e7929541eC2318f3dCF7e"
	// BaseSepoliaUSDCName is the EIP-712 domain name: "USDC" on Base Sepolia, NOT "USD Coin" (that is mainnet).
	BaseSepoliaUSDCName = "USDC"
	// BaseSepoliaUSDCVersion is the EIP-712 domain version.
	BaseSepoliaUSDCVersion = "2"
)

// EIP-712 type strings. Their keccak256 hashes are the type hashes the contract checks.
const (
	domainType                    = "EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)"
	transferWithAuthorizationType = "TransferWithAuthorization(address from,address to,uint256 value,uint256 validAfter,uint256 validBefore,bytes32 nonce)"
)

// ErrInvalidDomain is returned for a domain that cannot be hashed (empty name/version, zero chain or contract).
var ErrInvalidDomain = errors.New("invalid EIP-712 domain")

// Domain is the EIP-712 domain of an EIP-3009 token contract.
type Domain struct {
	Name              string
	Version           string
	ChainID           uint64
	VerifyingContract common.Address
}

// BaseSepoliaUSDCDomain returns the domain of USDC on Base Sepolia (x402-protocol.md, verified live).
func BaseSepoliaUSDCDomain() Domain {
	return Domain{
		Name:              BaseSepoliaUSDCName,
		Version:           BaseSepoliaUSDCVersion,
		ChainID:           BaseSepoliaChainID,
		VerifyingContract: common.HexToAddress(BaseSepoliaUSDC),
	}
}

// Validate reports whether every field of the domain is set.
func (d Domain) Validate() error {
	switch {
	case d.Name == "":
		return fmt.Errorf("%w: empty name", ErrInvalidDomain)
	case d.Version == "":
		return fmt.Errorf("%w: empty version", ErrInvalidDomain)
	case d.ChainID == 0:
		return fmt.Errorf("%w: zero chain id", ErrInvalidDomain)
	case d.VerifyingContract == (common.Address{}):
		return fmt.Errorf("%w: zero verifying contract", ErrInvalidDomain)
	}
	return nil
}

// Separator returns the EIP-712 domain separator:
// keccak256(typeHash ‖ keccak256(name) ‖ keccak256(version) ‖ uint256(chainId) ‖ address(verifyingContract)).
func (d Domain) Separator() (common.Hash, error) {
	if err := d.Validate(); err != nil {
		return common.Hash{}, err
	}
	return crypto.Keccak256Hash(
		crypto.Keccak256([]byte(domainType)),
		crypto.Keccak256([]byte(d.Name)),
		crypto.Keccak256([]byte(d.Version)),
		word(new(big.Int).SetUint64(d.ChainID)),
		common.LeftPadBytes(d.VerifyingContract.Bytes(), 32),
	), nil
}

// word ABI-encodes a non-negative integer as a 32-byte big-endian word. Callers guarantee 0 <= v < 2^256.
func word(v *big.Int) []byte { return v.FillBytes(make([]byte, 32)) }
