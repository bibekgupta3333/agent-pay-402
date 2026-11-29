package evm

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// SignatureLength is the length of an r‖s‖v signature.
const SignatureLength = 65

// ErrInvalidSignature is returned for a malformed, non-canonical or unrecoverable signature.
var ErrInvalidSignature = errors.New("invalid signature")

// NormalizeV converts a go-ethereum signature (v ∈ {0,1}) into the r‖s‖v form x402 sends (v ∈ {27,28}).
// It returns a new slice and leaves sig untouched.
func NormalizeV(sig []byte) ([]byte, error) {
	if len(sig) != SignatureLength || sig[64] > 1 {
		return nil, fmt.Errorf("%w: want 65 bytes with v in {0,1}", ErrInvalidSignature)
	}
	out := make([]byte, SignatureLength)
	copy(out, sig)
	out[64] += 27
	return out, nil
}

// SignDigest signs digest with key and returns r‖s‖v with v ∈ {27,28}. crypto.Sign yields low-s.
func SignDigest(digest common.Hash, key *ecdsa.PrivateKey) ([]byte, error) {
	sig, err := crypto.Sign(digest[:], key)
	if err != nil {
		return nil, fmt.Errorf("sign digest: %w", err)
	}
	return NormalizeV(sig)
}

// RecoverSigner returns the address that produced sig (r‖s‖v, v ∈ {27,28}) over digest.
// High-s signatures are rejected, like the x402 facilitator does (invalid_exact_evm_non_canonical_signature).
func RecoverSigner(digest common.Hash, sig []byte) (common.Address, error) {
	if len(sig) != SignatureLength {
		return common.Address{}, fmt.Errorf("%w: length %d", ErrInvalidSignature, len(sig))
	}
	v := sig[64]
	if v != 27 && v != 28 {
		return common.Address{}, fmt.Errorf("%w: v=%d, want 27 or 28", ErrInvalidSignature, v)
	}
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64])
	if !crypto.ValidateSignatureValues(v-27, r, s, true) {
		return common.Address{}, fmt.Errorf("%w: r/s out of range or high s", ErrInvalidSignature)
	}
	raw := make([]byte, SignatureLength)
	copy(raw, sig)
	raw[64] = v - 27
	pub, err := crypto.SigToPub(digest[:], raw)
	if err != nil {
		return common.Address{}, fmt.Errorf("%w: %w", ErrInvalidSignature, err)
	}
	return crypto.PubkeyToAddress(*pub), nil
}
