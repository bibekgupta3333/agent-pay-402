package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	for name, ok := range map[string]bool{
		"research-agent":          true,
		"a":                       true,
		"démo 7":                  true,
		strings.Repeat("é", 64):   true,
		"":                        false,
		strings.Repeat("a", 65):   false,
		" lead":                   false,
		"trail ":                  false,
		"tab\tinside":             false,
		"new\nline":               false,
		" nbsp":                   false,
		string([]byte{0xff, 'a'}): false,
	} {
		err := ValidateName(name)
		if (err == nil) != ok {
			t.Errorf("ValidateName(%q) = %v, want ok=%v", name, err, ok)
		}
		if err != nil && !errors.Is(err, ErrInvalidName) {
			t.Errorf("ValidateName(%q) error %v is not ErrInvalidName", name, err)
		}
	}
}

func TestParseStatus(t *testing.T) {
	for in, want := range map[string]Status{"active": StatusActive, "paused": StatusPaused} {
		if got, err := ParseStatus(in); err != nil || got != want {
			t.Errorf("ParseStatus(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "Active", "deleted", "paused "} {
		if _, err := ParseStatus(in); !errors.Is(err, ErrInvalidStatus) {
			t.Errorf("ParseStatus(%q) err = %v, want ErrInvalidStatus", in, err)
		}
	}
}

func TestAPIKeyFormat(t *testing.T) {
	var raw [KeyRandomBytes]byte
	for i := range raw {
		raw[i] = byte(i)
	}
	k := NewAPIKey(raw)
	if !regexp.MustCompile(`^apk_test_[A-Z2-7]{52}$`).MatchString(k.Reveal()) {
		t.Fatalf("key %q is not apk_test_ + unpadded base32 of 32 bytes", k.Reveal())
	}
	if k.Hash() != sha256.Sum256([]byte(k.Reveal())) {
		t.Fatal("Hash is not sha256 of the whole key")
	}
	if p := k.DisplayPrefix(); p != k.Reveal()[:13] || !strings.HasPrefix(p, KeyPrefix) {
		t.Fatalf("DisplayPrefix = %q", p)
	}
	raw[0] ^= 1
	if NewAPIKey(raw).Reveal() == k.Reveal() {
		t.Fatal("different randomness gave the same key")
	}
}

// TestAPIKeyRedacted: no formatting, JSON or slog path prints the key.
func TestAPIKeyRedacted(t *testing.T) {
	k := NewAPIKey(sha256.Sum256([]byte("fixture randomness")))
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("x", "key", k, "created", Created{APIKey: k})
	slog.New(slog.NewTextHandler(&logs, nil)).Info("x", "key", k, "created", Created{APIKey: k})
	js, err := json.Marshal(map[string]any{"k": k, "c": Created{APIKey: k}})
	if err != nil {
		t.Fatal(err)
	}
	out := logs.String() + string(js) + fmt.Sprintf("%v %+v %#v %s %q %x", k, k, k, k, k, k) +
		fmt.Sprintf("%v %+v %#v", Created{APIKey: k}, Created{APIKey: k}, Created{APIKey: k})
	if !strings.Contains(out, "[redacted]") {
		t.Fatalf("capture looks empty: %q", out)
	}
	secret := strings.TrimPrefix(k.Reveal(), KeyPrefix)
	if strings.Contains(out, secret[:8]) {
		t.Fatalf("output leaks the key: %s", out)
	}
}
