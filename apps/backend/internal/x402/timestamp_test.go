package x402

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestTimestampJSON(t *testing.T) {
	ok := map[string]Timestamp{
		`"0"`:                  0,
		`"1740672154"`:         1740672154,
		`"999999999999999999"`: 999999999999999999,
	}
	for in, want := range ok {
		var got Timestamp
		if err := json.Unmarshal([]byte(in), &got); err != nil {
			t.Fatalf("unmarshal %s: %v", in, err)
		}
		if got != want {
			t.Fatalf("unmarshal %s = %d, want %d", in, got, want)
		}
		out, err := json.Marshal(got)
		if err != nil || string(out) != in {
			t.Fatalf("marshal %d = %s, %v; want %s", got, out, err, in)
		}
	}
	bad := []string{
		`1740672154`, `""`, `"01"`, `"-1"`, `"+1"`, `"1.5"`, `"1e3"`, `" 1"`, `null`,
		`"1000000000000000000"`, `"0x10"`,
	}
	for _, in := range bad {
		var got Timestamp
		if err := json.Unmarshal([]byte(in), &got); !errors.Is(err, ErrTimestamp) {
			t.Errorf("unmarshal %s: err = %v, want ErrTimestamp", in, err)
		}
	}
	if _, err := json.Marshal(Timestamp(-1)); !errors.Is(err, ErrTimestamp) {
		t.Errorf("marshal -1: err = %v, want ErrTimestamp", err)
	}
}

func TestTimestampTime(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 900_000_000, time.UTC)
	ts := TimestampOf(now)
	if !ts.Time().Equal(now.Truncate(time.Second)) {
		t.Fatalf("round trip = %v, want %v", ts.Time(), now.Truncate(time.Second))
	}
}
