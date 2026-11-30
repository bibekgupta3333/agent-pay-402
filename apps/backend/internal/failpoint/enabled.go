//go:build failpoint

package failpoint

import (
	"os"
	"time"
)

// Enabled reports whether this binary supports crash hooks.
const Enabled = true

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
	// Signal delivery can lag behind Kill returning. Keep this goroutine at the hook.
	for {
		time.Sleep(time.Hour)
	}
}

// InjectFor targets one consumer when AGENTPAY_FAILPOINT_TARGET is configured.
func InjectFor(name, target string) {
	if selected := os.Getenv("AGENTPAY_FAILPOINT_TARGET"); selected != "" && selected != target {
		return
	}
	Inject(name)
}
