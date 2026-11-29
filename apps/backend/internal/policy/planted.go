package policy

import "time"

// planted proves the lint rule bans time.Now outside internal/clock. This branch is never merged.
func planted() time.Time { return time.Now() }

var _ = planted
