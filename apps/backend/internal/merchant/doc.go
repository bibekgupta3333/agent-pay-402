// Package merchant is the demo seller's upstream: five data APIs (market data,
// fundamentals, news, sentiment, premium report) that return canned, deterministic
// JSON keyed by ticker (D-24). It knows nothing about payments; the AgentPay gateway
// sits in front of it and only forwards paid requests.
//
// Two query knobs drive failure tests: delay_ms=N (0..MaxDelay) waits before
// answering, and fail=1 answers 500 so the gateway's "no settle on upstream error"
// path (D-05) can be exercised.
package merchant
