//go:build !failpoint

// Package failpoint supplies hooks for process recovery tests.
package failpoint

// Enabled reports whether this binary supports crash hooks.
const Enabled = false

// Inject is removed from production builds by the compiler.
func Inject(string) {}

// InjectFor is removed from production builds by the compiler.
func InjectFor(string, string) {}
