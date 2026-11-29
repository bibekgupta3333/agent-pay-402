package evm

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

func TestRecoverSignerRejectsMalformed(t *testing.T) {
	_, _, v := loadVector(t)
	digest := common.HexToHash(v.Digest)
	good := hexutil.MustDecode(v.Signature)

	// The same signature with s flipped to n-s (and v toggled) is valid ECDSA but non-canonical.
	n := crypto.S256().Params().N
	s := new(big.Int).SetBytes(good[32:64])
	highS := append([]byte{}, good...)
	new(big.Int).Sub(n, s).FillBytes(highS[32:64])
	highS[64] = 27 + (28 - good[64])

	cases := map[string][]byte{
		"short":     good[:64],
		"long":      append(append([]byte{}, good...), 0),
		"v is 0/1":  append(append([]byte{}, good[:64]...), good[64]-27),
		"v is 29":   append(append([]byte{}, good[:64]...), 29),
		"high s":    highS,
		"zero r, s": append(make([]byte, 64), 27),
	}
	for name, sig := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := RecoverSigner(digest, sig); !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("err = %v, want ErrInvalidSignature", err)
			}
		})
	}
}

func TestNormalizeV(t *testing.T) {
	sig := make([]byte, SignatureLength)
	sig[64] = 1
	out, err := NormalizeV(sig)
	if err != nil || out[64] != 28 || sig[64] != 1 {
		t.Fatalf("NormalizeV = %v, %v (input v now %d)", out, err, sig[64])
	}
	sig[64] = 27
	if _, err := NormalizeV(sig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("already-normalised v accepted: %v", err)
	}
	if _, err := NormalizeV(sig[:64]); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("short signature accepted: %v", err)
	}
}
