# memory.md

Context and reasoning that isn't obvious from the docs or git history. Newest first.

## 2026-11-28 — Planning phase

- **Scope was cut on purpose.** The original pitch listed Redis, SQS/EventBridge, ECS Fargate, KMS and twelve
  modules. For a one-person learning project that becomes infrastructure plumbing instead of payment engineering.
  Postgres covers idempotency (rows), budget races (one conditional `UPDATE`, D-12) and events (transactional outbox,
  D-25). AWS is an optional M6 stretch (D-38). See the verdict table in `docs/investigation.md` §4.
- **The nonce is the chain-level idempotency key (D-16).** Generate one random 32-byte EIP-3009 nonce per payment,
  store it *before* signing, and re-send the same signed authorization on every retry. The USDC contract executes an
  authorization at most once, so a double charge is impossible even if our DB is wrong. Don't derive the nonce from
  the payment ID with a hash unless the derivation is documented and collision-free per payer; random + stored is
  simpler.
- **`authorizationState(payer, nonce)` resolves `UNKNOWN` (D-18).** With a short `validBefore` (D-19, 120 s), an
  unused authorization past its window can never execute, so `FAILED` + release is safe. Before expiry, wait; never
  release on a guess (D-17).
- **x402 research gotchas (verified live 2026-11-28, see `docs/x402-protocol.md`):** Base Sepolia USDC's EIP-712
  domain name is `"USDC"` (mainnet is `"USD Coin"`), version `"2"`. `authorizationState` also returns `true` for a
  *canceled* nonce, so confirm settlement with the `AuthorizationUsed` event or the stored tx receipt.
  `https://sepolia.base.org` caps `eth_getLogs` at 200 blocks — keep the tx hash from every settle response.
  The reference facilitator requires an exact amount match and `validBefore ≥ now + 6 s`. `x402.org/facilitator`
  supports v2 `exact` on `eip155:84532` with no API key.
- **The seller settles only after the upstream succeeds (D-05)** so a buyer isn't charged for a 500. The cost: the
  seller does the work before it is paid. Fine for cheap, fixed-price calls; revisit for expensive ones.
- **Why custodial keys in the sandbox (D-21):** the policy engine must sit in the signing path, otherwise an agent
  holding its own key can bypass every limit. Keys are testnet-only and AES-GCM-encrypted; KMS slots in behind
  `Signer` later.
- **422, not 402, for business denials** (insufficient budget, policy). 402 is reserved for the x402 protocol so a
  client never confuses "you must pay" with "you may not pay".
- **raftkv lessons applied from day one:** plan real-process crash tests for the glue (not just pure-core unit tests),
  give every safety check a planted failure, prove each injected fault actually happened, and re-read docs against
  code at every milestone exit.
- **Open:** which public facilitator supports `eip155:84532` without auth (validate in M1, WBS 1.x); license (D-41).
