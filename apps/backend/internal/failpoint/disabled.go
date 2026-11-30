//go:build !failpoint

// Package failpoint supplies hooks for process recovery tests.
package failpoint

// Inject is removed from production builds by the compiler.
func Inject(string) {}
