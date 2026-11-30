//go:build integration && plant_noguard

package budget

// The planted build forces over-limit attempts to hit the schema CHECK instead
// of returning ErrInsufficientBudget from a zero-row guarded update.
const reserveGuard = ""
