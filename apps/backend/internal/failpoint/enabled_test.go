//go:build failpoint && unix

package failpoint

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func TestFailpointKillsTaggedProcess(t *testing.T) {
	if os.Getenv("AGENTPAY_FAILPOINT_CHILD") == "1" {
		Inject("test.other")
		Inject("test.kill")
		t.Fatal("matching hook did not kill the child")
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestFailpointKillsTaggedProcess$")
	cmd.Env = append(os.Environ(), "AGENTPAY_FAILPOINT_CHILD=1", "AGENTPAY_FAILPOINT=test.kill")
	var killed *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &killed) {
		t.Fatalf("tagged child returned %v, want SIGKILL", err)
	}
	if status, ok := killed.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("tagged child exit = %v, want SIGKILL", killed.Sys())
	}
}
