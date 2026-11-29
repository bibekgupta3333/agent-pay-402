package agent

import (
	"errors"
	"fmt"
	"time"
	"unicode"
	"unicode/utf8"
)

// Status is an agent's lifecycle state (D-20). A paused agent still authenticates; its
// purchases are denied by policy (D-22).
type Status string

// Agent statuses, as the agents.status CHECK allows them.
const (
	StatusActive Status = "active"
	StatusPaused Status = "paused"
)

// MaxNameLen is the agents.name CHECK bound, in characters.
const MaxNameLen = 64

// Errors returned by the agent service and repository.
var (
	ErrNotFound        = errors.New("agent not found")
	ErrNameTaken       = errors.New("agent name already taken")
	ErrInvalidName     = errors.New("invalid agent name")
	ErrInvalidStatus   = errors.New("invalid agent status")
	ErrVersionConflict = errors.New("agent version conflict")
)

// Agent is an agent as the admin API shows it. It never carries the API key or the
// encrypted wallet key: the key is only in Created, once.
type Agent struct {
	ID            string // UUIDv7
	Name          string
	Status        Status
	Version       int
	WalletAddress string // lowercase 0x hex
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ParseStatus accepts exactly "active" or "paused". Pure.
func ParseStatus(s string) (Status, error) {
	switch Status(s) {
	case StatusActive, StatusPaused:
		return Status(s), nil
	default:
		return "", fmt.Errorf("%w: %q (want active or paused)", ErrInvalidStatus, s)
	}
}

// ValidateName mirrors the agents.name CHECK and also refuses control characters and
// surrounding spaces, so names render and log cleanly. Pure.
func ValidateName(name string) error {
	if err := checkRunes(name); err != nil {
		return err
	}
	if n := utf8.RuneCountInString(name); n == 0 || n > MaxNameLen {
		return fmt.Errorf("%w: want 1 to %d characters", ErrInvalidName, MaxNameLen)
	}
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	if unicode.IsSpace(first) || unicode.IsSpace(last) {
		return fmt.Errorf("%w: leading or trailing space", ErrInvalidName)
	}
	return nil
}

// ValidateNamePrefix checks a ?q= name-prefix filter: at most MaxNameLen characters of valid
// UTF-8 without control characters (Postgres refuses NUL and invalid UTF-8 with an error, not
// an empty result). Empty means no filter. Pure.
func ValidateNamePrefix(q string) error {
	if err := checkRunes(q); err != nil {
		return err
	}
	if utf8.RuneCountInString(q) > MaxNameLen {
		return fmt.Errorf("%w: at most %d characters", ErrInvalidName, MaxNameLen)
	}
	return nil
}

// checkRunes refuses invalid UTF-8 and control characters. Pure.
func checkRunes(s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%w: not UTF-8", ErrInvalidName)
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: control character", ErrInvalidName)
		}
	}
	return nil
}
