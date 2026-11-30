//go:build failpoint

package failpoint

import "os"

// Inject kills only the current test build when it reaches the configured hook.
func Inject(name string) {
	if name == "" || os.Getenv("AGENTPAY_FAILPOINT") != name {
		return
	}
	process, err := os.FindProcess(os.Getpid())
	if err != nil {
		panic(err)
	}
	if err := process.Kill(); err != nil {
		panic(err)
	}
}
