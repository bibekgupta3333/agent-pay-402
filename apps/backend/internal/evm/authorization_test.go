package evm

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/money"
)

func TestBuildAuthorization(t *testing.T) {
	from := common.HexToAddress("0x857b06519E91e3A54538791bDbb0E22373e36b66")
	to := common.HexToAddress("0x209693Bc6afc0C5328bA36FaF03C514EF312287C")
	now := time.Unix(1740672089, 0)
	before := now.Add(120 * time.Second) // D-19 default window
	nonce := [32]byte{0xf3, 0x74}

	type args struct {
		from, to      common.Address
		value         money.Amount
		after, before time.Time
		nonce         [32]byte
	}
	ok := args{from, to, 10_000, now, before, nonce}
	cases := []struct {
		name    string
		mutate  func(*args)
		wantErr bool
	}{
		{"valid", func(*args) {}, false},
		{"one atomic unit", func(a *args) { a.value = 1 }, false},
		{"window of one second", func(a *args) { a.before = a.after.Add(time.Second) }, false},
		{"zero from", func(a *args) { a.from = common.Address{} }, true},
		{"zero to", func(a *args) { a.to = common.Address{} }, true},
		{"pay self", func(a *args) { a.to = a.from }, true},
		{"zero value", func(a *args) { a.value = 0 }, true},
		{"negative value", func(a *args) { a.value = -1 }, true},
		{"before equals after", func(a *args) { a.before = a.after }, true},
		{"before precedes after", func(a *args) { a.before = a.after.Add(-time.Second) }, true},
		{"sub-second window", func(a *args) { a.before = a.after.Add(500 * time.Millisecond) }, true},
		{"after before epoch", func(a *args) { a.after = time.Unix(-1, 0) }, true},
		{"zero nonce", func(a *args) { a.nonce = [32]byte{} }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := ok
			tc.mutate(&a)
			got, err := BuildAuthorization(a.from, a.to, a.value, a.after, a.before, a.nonce)
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidAuthorization) {
					t.Fatalf("err = %v, want ErrInvalidAuthorization", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := Authorization{a.from, a.to, a.value, a.after.Unix(), a.before.Unix(), a.nonce}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestNewNonce(t *testing.T) {
	src := bytes.Repeat([]byte{0xab}, 32)
	n, err := NewNonce(bytes.NewReader(src))
	if err != nil || !bytes.Equal(n[:], src) {
		t.Fatalf("NewNonce = %x, %v", n, err)
	}
	if _, err := NewNonce(bytes.NewReader(src[:31])); err == nil {
		t.Fatal("short reader accepted")
	}
	if _, err := NewNonce(bytes.NewReader(make([]byte, 32))); !errors.Is(err, ErrInvalidAuthorization) {
		t.Fatalf("all-zero nonce: err = %v", err)
	}
	a, errA := NewNonce(rand.Reader)
	b, errB := NewNonce(rand.Reader)
	if errA != nil || errB != nil || a == b {
		t.Fatalf("crypto/rand nonces: %x %v, %x %v", a, errA, b, errB)
	}
}

func TestNewRandomNonce(t *testing.T) {
	a, errA := NewRandomNonce()
	b, errB := NewRandomNonce()
	if errA != nil || errB != nil || a == b || a == [32]byte{} {
		t.Fatalf("NewRandomNonce: %x %v, %x %v", a, errA, b, errB)
	}
}

func TestAuthorizationValidate(t *testing.T) {
	ok := Authorization{
		From:  common.HexToAddress("0x857b06519E91e3A54538791bDbb0E22373e36b66"),
		To:    common.HexToAddress("0x209693Bc6afc0C5328bA36FaF03C514EF312287C"),
		Value: 1, ValidAfter: 0, ValidBefore: 1, Nonce: [32]byte{1},
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("minimal valid authorization refused: %v", err)
	}
	cases := map[string]func(*Authorization){
		"zero from":       func(a *Authorization) { a.From = common.Address{} },
		"zero to":         func(a *Authorization) { a.To = common.Address{} },
		"from equals to":  func(a *Authorization) { a.To = a.From },
		"zero value":      func(a *Authorization) { a.Value = 0 },
		"negative value":  func(a *Authorization) { a.Value = -1 },
		"negative after":  func(a *Authorization) { a.ValidAfter = -1 },
		"before == after": func(a *Authorization) { a.ValidBefore = a.ValidAfter },
		"before < after":  func(a *Authorization) { a.ValidAfter = 2 },
		"zero nonce":      func(a *Authorization) { a.Nonce = [32]byte{} },
	}
	for name, mutate := range cases {
		a := ok
		mutate(&a)
		if err := a.Validate(); !errors.Is(err, ErrInvalidAuthorization) {
			t.Errorf("%s: err = %v, want ErrInvalidAuthorization", name, err)
		}
	}
}

func TestSignatureRecoversToSigner(t *testing.T) {
	for range 16 { // several keys so both v=27 and v=28 are exercised
		key, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		addr := crypto.PubkeyToAddress(key.PublicKey)
		nonce, err := NewNonce(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Unix(1_800_000_000, 0)
		a, err := BuildAuthorization(addr, common.HexToAddress("0x209693Bc6afc0C5328bA36FaF03C514EF312287C"),
			10_000, now, now.Add(120*time.Second), nonce)
		if err != nil {
			t.Fatal(err)
		}
		digest, err := TypedDataHash(BaseSepoliaUSDCDomain(), a)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := SignDigest(digest, key)
		if err != nil {
			t.Fatal(err)
		}
		if len(sig) != SignatureLength || (sig[64] != 27 && sig[64] != 28) {
			t.Fatalf("signature len %d v %d, want 65 and v in {27,28}", len(sig), sig[64])
		}
		got, err := RecoverSigner(digest, sig)
		if err != nil {
			t.Fatal(err)
		}
		if got != addr {
			t.Fatalf("recovered %s, want %s", got.Hex(), addr.Hex())
		}
		// A different message must not recover to the signer.
		a.Value++
		other, err := TypedDataHash(BaseSepoliaUSDCDomain(), a)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := RecoverSigner(other, sig); err == nil && got == addr {
			t.Fatal("signature verified for a different value")
		}
	}
}
