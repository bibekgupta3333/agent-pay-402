package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Mode is what one agentpayd process runs (D-01).
type Mode string

// The run modes and one-shot commands.
const (
	ModeAPI     Mode = "api"
	ModeGateway Mode = "gateway"
	ModeWorker  Mode = "worker"
	ModeAll     Mode = "all"
	ModeMigrate Mode = "migrate"
	ModeAudit   Mode = "audit"
	ModeDemo    Mode = "demo"
	ModeRelay   Mode = "relay"
	ModeReport  Mode = "report"
)

// Usage is printed to stderr when the command line is wrong.
const Usage = `usage: agentpayd [-h | --help] [--version] <mode>

modes:
  api       buyer broker and admin API (API_ADDR, default :8080)
  gateway   seller gateway (GATEWAY_ADDR, default :8081)
  worker    background loops and health metrics (WORKER_ADDR, default :8082)
  all       api, gateway and worker in one process
  migrate   apply database migrations and exit
  audit     check ledger and payment invariants and exit
  demo      run all scenarios against the running mock API and exit
  relay --republish-since <RFC3339>
            replay retained published outbox events and exit
  report [YYYY-MM-DD]
            reconcile settled payments by UTC day (default yesterday)
`

// ErrUsage means the command line is wrong; the caller prints Usage and exits 2.
var ErrUsage = errors.New("usage")

// Command is the parsed command line.
type Command struct {
	Help           bool // print usage to stdout and exit 0
	Version        bool // print the version and exit
	Mode           Mode
	RepublishSince time.Time
	ReportDay      time.Time // zero selects the previous UTC day
}

// ParseArgs parses the arguments after the program name. It is pure: no I/O, no globals.
func ParseArgs(args []string) (Command, error) {
	if len(args) > 0 && args[0] == string(ModeRelay) {
		return parseRelayArgs(args[1:])
	}
	if len(args) == 1 {
		switch args[0] {
		case "-h", "-help", "--help":
			return Command{Help: true}, nil
		case "--version", "-version":
			return Command{Version: true}, nil
		}
	}
	if len(args) == 2 && args[0] == string(ModeReport) {
		day, err := time.Parse(time.DateOnly, args[1])
		if err != nil || day.Year() < 1 || day.IsZero() {
			return Command{}, fmt.Errorf("%w: report day must be YYYY-MM-DD", ErrUsage)
		}
		return Command{Mode: ModeReport, ReportDay: day}, nil
	}
	if len(args) != 1 {
		return Command{}, fmt.Errorf("%w: want exactly one mode, got %d arguments", ErrUsage, len(args))
	}
	switch m := Mode(args[0]); m {
	case ModeAPI, ModeGateway, ModeWorker, ModeAll, ModeMigrate, ModeAudit, ModeDemo, ModeReport:
		return Command{Mode: m}, nil
	default:
		return Command{}, fmt.Errorf("%w: unknown mode %q", ErrUsage, args[0])
	}
}

func parseRelayArgs(args []string) (Command, error) {
	const flag = "--republish-since"
	var timestamp string
	switch {
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		return Command{Help: true}, nil
	case len(args) == 1 && strings.HasPrefix(args[0], flag+"="):
		timestamp = strings.TrimPrefix(args[0], flag+"=")
	case len(args) == 2 && args[0] == flag:
		timestamp = args[1]
	default:
		return Command{}, fmt.Errorf("%w: relay requires %s <RFC3339>", ErrUsage, flag)
	}
	since, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return Command{}, fmt.Errorf("%w: %s requires an RFC3339 timestamp", ErrUsage, flag)
	}
	return Command{Mode: ModeRelay, RepublishSince: since.UTC()}, nil
}
