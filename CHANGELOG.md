# Changelog

All notable changes to this project are documented here.
Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versioning: [SemVer](https://semver.org/).

## [Unreleased]

### Docs

- Planning phase: initial investigation and analysis (`docs/investigation.md`), binding design decisions D-01..D-41
  and milestones M0–M6 (`docs/design-decisions.md`), architecture, system design (payment state machine, crash
  matrix, reconciliation), API design, data model, x402 V2 protocol notes, coding standards (70 % OOP / 30 %
  functional, own-framework rule), testing strategy, implementation roadmap, `WBS.md`, and dashboard wireframes
  (`docs/wireframes.md`, `docs/wireframes/index.html`).
- Cross-doc review folded back into the decisions: approve+reserve in one transaction and `abandon`
  (D-13), settle failures go to `UNKNOWN` (D-17), stored authorization window (D-19), `chain:inbound` counter-account
  (D-10), withheld body on settle failure / rule G-1 (D-05), in-flight idempotency `409` (D-15), x402 gotchas
  (USDC domain name, canceled nonces, `eth_getLogs` limit) in D-18/D-21.
- Project hygiene: `Agent.md`, `CLAUDE.md`, `CONTRIBUTING.md`, `memory.md`, this changelog.
