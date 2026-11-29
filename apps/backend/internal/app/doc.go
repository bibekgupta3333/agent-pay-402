// Package app parses the agentpayd command line and runs one mode: api, gateway,
// worker, all or migrate (D-01). It owns process lifecycle and graceful shutdown
// (D-49); cmd/agentpayd only wires real dependencies into it.
package app
