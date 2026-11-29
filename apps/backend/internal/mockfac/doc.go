// Package mockfac is the mock x402 facilitator behind cmd/mockfacilitator (D-04): /verify with real
// EIP-712 signature checks, /settle that records each (payer, nonce) once like the USDC contract, /supported,
// a scenario switch for fault tests (D-35), and a fake chain view (JSON-RPC) backed by the same record so the
// reconciler (D-18) runs unchanged against it. There is no chain, no balance and no key; state is in memory.
package mockfac
