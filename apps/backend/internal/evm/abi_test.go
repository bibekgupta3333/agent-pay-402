package evm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"
)

// abiWordOf encodes v as a 32-byte big-endian word.
func abiWordOf(v uint64) []byte {
	w := make([]byte, abiWord)
	binary.BigEndian.PutUint64(w[abiWord-8:], v)
	return w
}

// encodeString is the standard ABI encoding of a single string return value (independent of DecodeString).
func encodeString(s string) []byte {
	padded := (len(s) + abiWord - 1) / abiWord * abiWord
	tail := make([]byte, padded)
	copy(tail, s)
	return bytes.Join([][]byte{abiWordOf(32), abiWordOf(uint64(len(s))), tail}, nil)
}

func TestDecodeString(t *testing.T) {
	// name() as returned by the Base Sepolia USDC contract.
	live := hexutil.MustDecode("0x" +
		"0000000000000000000000000000000000000000000000000000000000000020" +
		"0000000000000000000000000000000000000000000000000000000000000004" +
		"5553444300000000000000000000000000000000000000000000000000000000")
	long := string(bytes.Repeat([]byte("x"), 70))
	nonStandardOffset := bytes.Join([][]byte{abiWordOf(64), make([]byte, 32), abiWordOf(2), []byte("hi")}, nil)

	good := map[string]struct {
		data []byte
		want string
	}{
		"live USDC":           {live, "USDC"},
		"empty":               {encodeString(""), ""},
		"multi-word":          {encodeString(long), long},
		"offset 64":           {nonStandardOffset, "hi"},
		"unpadded exact tail": {append(append(abiWordOf(32), abiWordOf(1)...), 'A'), "A"},
	}
	for name, tc := range good {
		got, err := DecodeString(tc.data)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, tc.want)
		}
	}

	huge := abiWordOf(32)
	huge[0] = 1
	bad := map[string][]byte{
		"nil":                nil,
		"one word":           abiWordOf(32),
		"63 bytes":           live[:63],
		"offset past end":    append(abiWordOf(64), abiWordOf(0)...),
		"offset max uint64":  append(abiWordOf(^uint64(0)), abiWordOf(0)...),
		"offset > 64 bits":   append(huge, abiWordOf(0)...),
		"length past end":    append(abiWordOf(32), abiWordOf(1)...),
		"length max uint64":  append(abiWordOf(32), abiWordOf(^uint64(0))...),
		"length > 64 bits":   append(abiWordOf(32), huge...),
		"truncated tail":     live[:64+3],
		"length one too far": append(append(abiWordOf(32), abiWordOf(5)...), []byte("USDC")...),
	}
	for name, data := range bad {
		if got, err := DecodeString(data); !errors.Is(err, ErrABIDecode) {
			t.Errorf("%s: got %q, %v; want ErrABIDecode", name, got, err)
		}
	}
}

func FuzzDecodeString(f *testing.F) {
	f.Add(encodeString("USDC"))
	f.Add(append(abiWordOf(32), abiWordOf(^uint64(0))...))
	f.Fuzz(func(t *testing.T, data []byte) {
		s, err := DecodeString(data) // must never panic
		if err == nil && len(s) > len(data) {
			t.Fatalf("decoded %d bytes from %d", len(s), len(data))
		}
	})
}
