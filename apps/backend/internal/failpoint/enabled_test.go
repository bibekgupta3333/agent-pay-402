//go:build failpoint && unix

package failpoint

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestFailpointKillsTaggedProcess(t *testing.T) {
	if os.Getenv("AGENTPAY_FAILPOINT_CHILD") == "1" {
		Inject("test.other")
		InjectFor("test.kill", "audit-sink")
		fmt.Println("unmatched target returned")
		InjectFor("test.kill", "stats")
		t.Fatal("matching hook did not kill the child")
	}
	//nolint:gosec // Re-executes the current test binary with a fixed test name.
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestFailpointKillsTaggedProcess$")
	cmd.Env = append(os.Environ(), "AGENTPAY_FAILPOINT_CHILD=1", "AGENTPAY_FAILPOINT=test.kill", "AGENTPAY_FAILPOINT_TARGET=stats")
	var killed *exec.ExitError
	out, err := cmd.CombinedOutput()
	if !errors.As(err, &killed) {
		t.Fatalf("tagged child returned %v, want SIGKILL", err)
	}
	if !bytes.Contains(out, []byte("unmatched target returned")) {
		t.Fatalf("the nonmatching consumer did not get past the hook: %q", out)
	}
	if status, ok := killed.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("tagged child exit = %v, want SIGKILL", killed.Sys())
	}
}
