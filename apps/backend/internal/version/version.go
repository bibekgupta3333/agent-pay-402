package version

// Version and Commit are overridden at build time, for example:
//
//	go build -ldflags "-X github.com/bibekgupta3333/agent-pay-402/apps/backend/internal/version.Version=v0.0.1"
var (
	Version = "dev"
	Commit  = "unknown"
)

// String returns "version (commit)".
func String() string { return Version + " (" + Commit + ")" }
