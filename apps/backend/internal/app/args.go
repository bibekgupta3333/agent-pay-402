package app

import (
	"errors"
	"fmt"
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
)

// Usage is printed to stderr when the command line is wrong.
const Usage = `usage: agentpayd [-h | --help] [--version] <mode>

modes:
  api       buyer broker and admin API (API_ADDR, default :8080)
  gateway   seller gateway (GATEWAY_ADDR, default :8081)
  worker    background loops
  all       api, gateway and worker in one process
  migrate   apply database migrations and exit
  audit     check ledger and payment invariants and exit
  demo      run all scenarios against the running mock API and exit
`

// ErrUsage means the command line is wrong; the caller prints Usage and exits 2.
var ErrUsage = errors.New("usage")

// Command is the parsed command line.
type Command struct {
	Help    bool // print usage to stdout and exit 0
	Version bool // print the version and exit
	Mode    Mode
}

// ParseArgs parses the arguments after the program name. It is pure: no I/O, no globals.
func ParseArgs(args []string) (Command, error) {
	if len(args) == 1 {
		switch args[0] {
		case "-h", "-help", "--help":
			return Command{Help: true}, nil
		case "--version", "-version":
			return Command{Version: true}, nil
		}
	}
	if len(args) != 1 {
		return Command{}, fmt.Errorf("%w: want exactly one mode, got %d arguments", ErrUsage, len(args))
	}
	switch m := Mode(args[0]); m {
	case ModeAPI, ModeGateway, ModeWorker, ModeAll, ModeMigrate, ModeAudit, ModeDemo:
		return Command{Mode: m}, nil
	default:
		return Command{}, fmt.Errorf("%w: unknown mode %q", ErrUsage, args[0])
	}
}
