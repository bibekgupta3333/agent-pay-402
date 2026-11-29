package evm

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ErrABIDecode is returned for return data that is not a well-formed ABI-encoded value.
var ErrABIDecode = errors.New("abi decode")

const abiWord = 32

// DecodeString ABI-decodes a single dynamic `string` return value: a head word holding the offset of the tail,
// then at that offset a length word followed by the bytes. Every offset and length is bounds-checked against
// data before it is used, so hostile return data cannot panic or allocate beyond its own size.
func DecodeString(data []byte) (string, error) {
	size := uint64(len(data))
	if size < 2*abiWord {
		return "", fmt.Errorf("%w: %d bytes, want at least 64", ErrABIDecode, size)
	}
	off, err := abiUint(data[:abiWord])
	if err != nil {
		return "", err
	}
	if off > size-abiWord { // size >= 64, so no underflow
		return "", fmt.Errorf("%w: string offset %d past end (%d bytes)", ErrABIDecode, off, size)
	}
	n, err := abiUint(data[off : off+abiWord])
	if err != nil {
		return "", err
	}
	start := off + abiWord
	if n > size-start {
		return "", fmt.Errorf("%w: string length %d past end (%d bytes)", ErrABIDecode, n, size)
	}
	return string(data[start : start+n]), nil
}

// abiUint reads a 32-byte big-endian word that must fit in 64 bits.
func abiUint(w []byte) (uint64, error) {
	for _, b := range w[:abiWord-8] {
		if b != 0 {
			return 0, fmt.Errorf("%w: word exceeds 64 bits", ErrABIDecode)
		}
	}
	return binary.BigEndian.Uint64(w[abiWord-8 : abiWord]), nil
}
