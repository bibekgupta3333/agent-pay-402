//go:build !failpoint

package failpoint

import "testing"

func TestFailpointDisabledWithoutTag(t *testing.T) {
	t.Setenv("AGENTPAY_FAILPOINT", "test.kill")
	Inject("test.kill")
	InjectFor("test.kill", "stats")
}
