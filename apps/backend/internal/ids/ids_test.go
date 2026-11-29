package ids

import (
	"bytes"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestNewV7Layout(t *testing.T) {
	now := time.UnixMilli(0x0193a0c47f1e)
	id, err := NewV7(now, bytes.NewReader(bytes.Repeat([]byte{0xff}, 10)))
	if err != nil {
		t.Fatal(err)
	}
	// timestamp, version nibble 7, variant bits 10, the rest all ones.
	if want := "0193a0c4-7f1e-7fff-bfff-ffffffffffff"; id != want {
		t.Fatalf("NewV7 = %s, want %s", id, want)
	}
	if !Valid(id) {
		t.Fatal("NewV7 output is not Valid")
	}
}

func TestNewV7SortsByTime(t *testing.T) {
	base := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	a, _ := NewV7(base, rand.Reader)
	b, _ := NewV7(base.Add(time.Millisecond), rand.Reader)
	if a >= b {
		t.Fatalf("later id %s does not sort after %s", b, a)
	}
}

func TestNewV7RandomFailure(t *testing.T) {
	boom := errors.New("boom")
	if _, err := NewV7(time.Unix(0, 0), iotest.ErrReader(boom)); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestValid(t *testing.T) {
	for s, want := range map[string]bool{
		"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01":  true,
		"0193A0C4-7F1E-7C3A-9B1D-2F6E8A4B5C01":  false, // canonical is lowercase
		"0193a0c47f1e7c3a9b1d2f6e8a4b5c01":      false,
		"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c0":   false,
		"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c0g":  false,
		"0193a0c4_7f1e-7c3a-9b1d-2f6e8a4b5c01":  false,
		"0193a0c4-7f1e-7c3a-9b1d-2f6e8a4b5c01 ": false,
		"":                                      false,
		strings.Repeat("a", 36):                 false,
	} {
		if got := Valid(s); got != want {
			t.Errorf("Valid(%q) = %v, want %v", s, got, want)
		}
	}
}
