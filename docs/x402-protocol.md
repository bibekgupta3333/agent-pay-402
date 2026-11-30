# x402 V2 Protocol Reference (for AgentPay)

> Scope: what AgentPay needs to implement x402 **V2**, HTTP transport, `exact` scheme, EIP-3009, USDC on **Base Sepolia**, with our own Go codec (stdlib + go-ethereum).
> Researched 2026-11-28 against `x402-foundation/x402@main`. Anything not confirmed from a source or on-chain call is marked **UNVERIFIED**.

**Canonical repo:** <https://github.com/x402-foundation/x402>. `github.com/coinbase/x402` still resolves, but the GitHub API reports it as a **fork** (`fork: true`). The foundation repo is upstream, and its Go module path is `github.com/x402-foundation/x402/go/v2`.

Primary sources (cited inline below by short name):

| Short name | URL |
|---|---|
| SPEC | <https://github.com/x402-foundation/x402/blob/main/specs/x402-specification-v2.md> |
| HTTP | <https://github.com/x402-foundation/x402/blob/main/specs/transports-v2/http.md> |
| EXACT | <https://github.com/x402-foundation/x402/blob/main/specs/schemes/exact/scheme_exact.md> |
| EXACT-EVM | <https://github.com/x402-foundation/x402/blob/main/specs/schemes/exact/scheme_exact_evm.md> |
| FAC | <https://github.com/x402-foundation/x402/blob/main/docs/core-concepts/facilitator.md> |
| NET | <https://github.com/x402-foundation/x402/blob/main/docs/core-concepts/network-and-token-support.mdx> |
| PAYID | <https://github.com/x402-foundation/x402/blob/main/specs/extensions/payment_identifier.md> |
| GO-REF | Reference Go impl: <https://github.com/x402-foundation/x402/tree/main/go> (`mechanisms/evm/...`, `http/...`) |

---

## 1. Request/response flow (default `authorization` flow)

The default flow is **verify → run resource → settle → respond** (SPEC §2, §6.1; EXACT "Payment Flow"). Funds move only after the handler succeeds.

```mermaid
sequenceDiagram
    autonumber
    participant C as Client (buyer / AgentPay broker)
    participant S as Resource server (seller / AgentPay gateway)
    participant F as Facilitator
    participant B as Base Sepolia (USDC)

    C->>S: GET /resource (no payment)
    S-->>C: 402 + PAYMENT-REQUIRED: base64(PaymentRequired)
    Note over C: pick accepts[i], build EIP-3009 auth,<br/>EIP-712 sign with payer key
    C->>S: GET /resource + PAYMENT-SIGNATURE: base64(PaymentPayload)
    S->>F: POST /verify {x402Version, paymentPayload, paymentRequirements}
    F->>B: eth_call checks (sig, balance, authorizationState, simulate)
    F-->>S: {isValid:true, payer}
    S->>S: execute protected handler
    S->>F: POST /settle {same body}
    F->>B: transferWithAuthorization(...) (facilitator pays gas)
    B-->>F: receipt
    F-->>S: {success:true, transaction, network, payer}
    S-->>C: 200 + body + PAYMENT-RESPONSE: base64(SettlementResponse)
```

If verification fails, the server returns 402 with `PAYMENT-REQUIRED` again (FAC "Interaction Flow" step 7). If settlement fails, it returns 402 with a failure `PAYMENT-RESPONSE` (HTTP "Settlement Response Delivery", FAC step 12).

## 2. HTTP headers

All three headers carry **base64-encoded JSON** (HTTP "Header Summary").

| Header | Direction | Payload | When |
|---|---|---|---|
| `PAYMENT-REQUIRED` | Server → Client | `PaymentRequired` | On a `402` (unpaid, or verify failed) |
| `PAYMENT-SIGNATURE` | Client → Server | `PaymentPayload` | On the paid retry of the same request |
| `PAYMENT-RESPONSE` | Server → Client | `SettlementResponse` | On the final response: `200` on success, `402` on settle failure |

- **Base64 alphabet:** the spec just says "base64". The reference Go code uses `base64.StdEncoding`, which is the standard alphabet **with `=` padding** (GO-REF `go/http/client.go`, `server.go`), and the spec's example header ends in `=`. Use `StdEncoding`. To be tolerant, also accept unpadded/URL-safe input when decoding (our choice, not spec-mandated).
- `PAYMENT-REQUIRED` is the canonical location. The 402 body is not part of the protocol ("Response bodies are a server implementation concern", HTTP "Response Body"). The reference server sends `{}` or `{"error": "..."}` as `application/json`, plus a `Cache-Control` header (GO-REF `createHTTPResponseV2`).
- Status mapping (HTTP "Error Handling"): `402` payment required / payment failed, `400` malformed payload, `500` server error, `200` success. The reference server uses `412` only for Permit2's `permit2_allowance_required` (not relevant to us).
- The facilitator also returns HTTP **400** for a malformed request. Observed live: `POST https://x402.org/facilitator/verify` with `{}` returned `400 {"isValid":false,"invalidReason":"missing_parameters",...}`.
- CORS: none of the headers is CORS-safelisted (HTTP "Browser clients"). Irrelevant for our server-to-server agent use.
- Optional facilitator→server-only header: `EXTENSION-RESPONSES` (base64 JSON). It is never forwarded to buyers (SPEC §7.2.1).

## 3. JSON shapes

All amounts and timestamps are **decimal strings**. `x402Version` and `maxTimeoutSeconds` are JSON numbers.

### 3.1 `PaymentRequired` (SPEC §5.1)

| Field | Type | Req | Notes |
|---|---|---|---|
| `x402Version` | number | ✓ | must be `2` |
| `error` | string | – | human-readable reason |
| `resource` | `ResourceInfo` | ✓ | `{url ✓, description?, mimeType?, serviceName? (≤32 ASCII), tags? (≤5), iconUrl?}` |
| `accepts` | `PaymentRequirements[]` | ✓ | the client picks one |
| `extensions` | object | – | `{ "<id>": { info, schema } }` |

`PaymentRequirements` (entries of `accepts`):

| Field | Type | Req | Notes |
|---|---|---|---|
| `scheme` | string | ✓ | `"exact"` |
| `network` | string | ✓ | CAIP-2, e.g. `"eip155:84532"` |
| `amount` | string | ✓ | atomic units (USDC has 6 decimals, so `"10000"` = $0.01) |
| `asset` | string | ✓ | token contract address |
| `payTo` | string | ✓ | recipient address |
| `maxTimeoutSeconds` | number | ✓ | maximum time for payment completion |
| `extra` | object | – | for exact/EIP-3009: `name` ✓, `version` ✓ (EIP-712 domain), `assetTransferMethod?` (default `"eip3009"`), `paymentFlow?` (default `"authorization"`) (EXACT-EVM §1, SPEC §6.1) |

### 3.2 `PaymentPayload` (SPEC §5.2)

| Field | Type | Req | Notes |
|---|---|---|---|
| `x402Version` | number | ✓ | `2` |
| `resource` | `ResourceInfo` | – | echo it from `PaymentRequired` |
| `accepted` | `PaymentRequirements` | ✓ | the chosen `accepts[i]`, echoed |
| `payload` | object | ✓ | exact/EVM: `{ signature, authorization }` |
| `extensions` | object | – | must echo the server's extension info (may append, may not remove) |

`payload.authorization` fields, all strings: `from`, `to`, `value`, `validAfter`, `validBefore`, `nonce` (0x + 64 hex). `payload.signature` is a 65-byte hex string (`0x` + r‖s‖v).

### 3.3 `SettlementResponse` (SPEC §5.3) and `VerifyResponse` (SPEC §5.4)

| SettleResponse field | Type | Req | Notes |
|---|---|---|---|
| `success` | bool | ✓ | |
| `errorReason` | string | – | machine code. Match on this field, never on the message text (SPEC §9) |
| `errorMessage` | string | – | free text |
| `payer` | string | – | |
| `transaction` | string | ✓ | tx hash, or `""` if nothing was broadcast. **Non-empty when `errorReason == "settlement_pending"`** |
| `network` | string | ✓ | CAIP-2 |
| `amount` | string | – | actual amount settled |
| `extensions` | object | – | |

VerifyResponse: `isValid` (bool ✓), `invalidReason?`, `invalidMessage?`, `payer?`, `extensions?`, `extra?`.

### 3.4 Worked example: Base Sepolia USDC, $0.01

Taken from SPEC/HTTP, with values that match on-chain reality (§7).

```http
HTTP/1.1 402 Payment Required
Content-Type: application/json
PAYMENT-REQUIRED: eyJ4NDAyVmVyc2lvbiI6Mi...   (base64 of the JSON below)

{}
```

```json
{
  "x402Version": 2,
  "error": "PAYMENT-SIGNATURE header is required",
  "resource": { "url": "https://gw.agentpay.local/demo/weather", "description": "Weather", "mimeType": "application/json" },
  "accepts": [{
    "scheme": "exact",
    "network": "eip155:84532",
    "amount": "10000",
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
    "payTo": "0x209693Bc6afc0C5328bA36FaF03C514EF312287C",
    "maxTimeoutSeconds": 60,
    "extra": { "name": "USDC", "version": "2" }
  }]
}
```

Retry with `PAYMENT-SIGNATURE: base64(...)`:

```json
{
  "x402Version": 2,
  "resource": { "url": "https://gw.agentpay.local/demo/weather", "description": "Weather", "mimeType": "application/json" },
  "accepted": {
    "scheme": "exact", "network": "eip155:84532", "amount": "10000",
    "asset": "0x036CbD53842c5426634e7929541eC2318f3dCF7e",
    "payTo": "0x209693Bc6afc0C5328bA36FaF03C514EF312287C",
    "maxTimeoutSeconds": 60, "extra": { "name": "USDC", "version": "2" }
  },
  "payload": {
    "signature": "0x2d6a7588...148b571c",
    "authorization": {
      "from": "0x857b06519E91e3A54538791bDbb0E22373e36b66",
      "to": "0x209693Bc6afc0C5328bA36FaF03C514EF312287C",
      "value": "10000",
      "validAfter": "1740672089",
      "validBefore": "1740672154",
      "nonce": "0xf3746613c2d920b5fdabc0856f2aeb2d4f88ee6037b8cc5d04a71a4462f13480"
    }
  }
}
```

Success response header `PAYMENT-RESPONSE` decodes to:
`{"success":true,"transaction":"0x1234…cdef","network":"eip155:84532","payer":"0x857b…6b66"}`.
Failure is a `402` whose `PAYMENT-RESPONSE` decodes to `{"success":false,"errorReason":"insufficient_funds","transaction":"","network":"eip155:84532","payer":"0x857b…"}` (HTTP).

(Fun fact: `authorizationState(0x857b…6b66, 0xf374…3480)` returns `true` on Base Sepolia today, so the spec's example authorization really was settled on chain.)

## 4. EVM `exact` scheme with EIP-3009

The sources: EXACT-EVM §1, GO-REF `mechanisms/evm/eip712.go`, `exact/client/scheme.go`, and `exact/facilitator/eip3009*.go`.

**EIP-712 domain** (from `extra.name`/`extra.version`, the chain ID, and `asset`):

```
EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)
name="USDC", version="2", chainId=84532, verifyingContract=0x036CbD53842c5426634e7929541eC2318f3dCF7e
```

**Primary type:**

```
TransferWithAuthorization(address from,address to,uint256 value,uint256 validAfter,uint256 validBefore,bytes32 nonce)
typehash = 0x7c7c6cdb67a18743f49ec6fa9b35f50d52ed05cbed4cc592e13b44501c1a2267   (matches on-chain TRANSFER_WITH_AUTHORIZATION_TYPEHASH())
```

Digest = `keccak256(0x1901 ‖ domainSeparator ‖ keccak256(typehash ‖ abi.encode(from,to,value,validAfter,validBefore,nonce)))`. Sign it with secp256k1 and encode as r‖s‖v with v ∈ {27, 28}. go-ethereum's `crypto.Sign` returns v ∈ {0,1}, so **add 27** (standard practice; **UNVERIFIED** whether the facilitator normalises v, so always send 27/28). The facilitator rejects high-s signatures (`invalid_exact_evm_non_canonical_signature`). `crypto.Sign` already produces low-s.

**How the reference client builds an authorization** (GO-REF `exact/client/scheme.go`):
- `to = payTo`, `value = amount` (must be **exactly equal**)
- `nonce` = 32 random bytes from crypto/rand, as `0x` + hex
- `validAfter = 0` ("V2 specific: no buffer on validAfter")
- `validBefore = now + maxTimeoutSeconds`

**Verification** (EXACT-EVM Phase 2, plus the checks the reference facilitator adds):
1. The signature recovers to `authorization.from`. Smart wallets use EIP-1271/6492, which doesn't apply to us.
2. `scheme`/`network` match, and `authorization.to == payTo`.
3. `value == amount` exactly (`invalid_exact_evm_payload_authorization_value_mismatch`).
4. `validBefore >= now + 6s` (6 s safety margin, GO-REF) and `validAfter <= now`.
5. `extra.name`/`extra.version` are present and equal the token's on-chain `name()`/`version()`.
6. The payer's balance is ≥ value.
7. `authorizationState(from, nonce) == false`, otherwise `invalid_exact_evm_nonce_already_used`.
8. A simulated `transferWithAuthorization` call succeeds.

**Settlement:** the facilitator calls `USDC.transferWithAuthorization(from,to,value,validAfter,validBefore,nonce, v,r,s | signature)` and pays the gas. The payer needs **no ETH**. The contract marks the nonce used and emits `AuthorizationUsed(address indexed authorizer, bytes32 indexed nonce)`.

**`authorizationState` is confirmed on Base Sepolia USDC.** These were live `eth_call`s against `https://sepolia.base.org`:
- `authorizationState(address,bytes32)`, selector `0xe94a0102`, returns `bool`. It returned `true` for the spec example nonce and `false` for a fresh random nonce.
- `AuthorizationUsed` topic0 = `0x98de503528ee59b575ef0c0a2576a82497bfc029a5685b209e9ec333479b10a5`. Both args are indexed (verified from live logs).
- `cancelAuthorization` is also supported: `CANCEL_AUTHORIZATION_TYPEHASH()` = `0x158b0a9e…7429` = `keccak256("CancelAuthorization(address authorizer,bytes32 nonce)")`. Note: a **canceled nonce also reads `true`** from `authorizationState` (EIP-3009 semantics; it emits `AuthorizationCanceled` instead of `AuthorizationUsed`).
- `transferWithAuthorization` selectors: `(…,uint8,bytes32,bytes32)` = `0xe3ee160e` and `(…,bytes)` = `0xcf092995`. Whether the `bytes` overload is deployed on this proxy is **UNVERIFIED**, and we don't need it because the facilitator submits.

## 5. Facilitator API (SPEC §7, GO-REF `go/http/facilitator_client.go`)

Base URL + path. `Content-Type: application/json`. Optional per-endpoint auth headers apply (none for x402.org).

| Endpoint | Request | Response |
|---|---|---|
| `POST /verify` | `{"x402Version":2,"paymentPayload":PaymentPayload,"paymentRequirements":PaymentRequirements}` | `VerifyResponse` |
| `POST /settle` | same body as /verify | `SettleResponse` |
| `GET /supported` | – | `{"kinds":[{x402Version,scheme,network,extra?}], "extensions":[string], "signers":{"eip155:*":[addr]}}` |

`/verify` is read-only and MUST NOT write state (SPEC §7.1). `/settle` MAY be called more than once only for multi-settle schemes. For `exact`, call it once, plus the reference "retry once on `settlement_pending`" described in §6.

**Error reasons.** Core list (SPEC §9): `insufficient_funds`, `invalid_exact_evm_payload_authorization_valid_after`, `…_valid_before`, `…_value_mismatch`, `invalid_exact_evm_payload_signature`, `invalid_exact_evm_payload_recipient_mismatch`, `invalid_network`, `invalid_payload`, `invalid_payment_requirements`, `invalid_scheme`, `unsupported_scheme`, `invalid_x402_version`, `invalid_transaction_state`, `unexpected_verify_error`, `unexpected_settle_error`, `settlement_pending` (non-terminal).

The reference EVM facilitator emits more codes, e.g. `invalid_exact_evm_nonce_already_used`, `invalid_exact_evm_insufficient_balance`, `invalid_exact_evm_signature`, `invalid_exact_evm_non_canonical_signature`, `invalid_exact_evm_token_name_mismatch`, `invalid_exact_evm_token_version_mismatch`, `invalid_exact_evm_transaction_simulation_failed`, `invalid_exact_evm_transaction_failed`, `invalid_exact_evm_transfer_event_mismatch` (GO-REF `exact/facilitator/errors.go`). Treat unknown codes as opaque terminal failures. `missing_parameters` was observed live.

**Public testnet facilitator: `https://x402.org/facilitator`.** It is the reference `DefaultFacilitatorURL` (GO-REF). NET says it is "Testnet only", with requirements "None", and that it "requires no setup". Live `GET https://x402.org/facilitator/supported` (2026-11-28, no API key) returned `{"x402Version":2,"scheme":"exact","network":"eip155:84532"}` among others, signer `eip155:* → 0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf`, and v1 `base-sepolia`. FAC warns not to use it for mainnet. Rate limits are **UNVERIFIED**. Re-validated 2026-11-29 (HTTP 200, no API key): the v2 `exact`/`eip155:84532` kind and the same signer are listed; the response is saved in `memory.md`, and a trimmed copy is the test fixture `apps/backend/internal/facilitator/testdata/supported_x402org.json`. It is the config default for `FACILITATOR_URL` when `FACILITATOR=public` (the mock defaults to `http://mockfacilitator:9002`).

## 6. Settlement ordering, failures, timeouts

- **Order for `exact` (default `authorization` flow):** verify → handler → settle → respond (SPEC §6.1, EXACT). `upfront` (settle → handler) is allowed for `exact`, but `authorization` SHOULD be preferred. A non-default flow MUST be advertised in `accepts[].extra.paymentFlow`. At least one check MUST run before the handler.
- **Handler fails under `authorization`:** the client is not charged, because the server simply never settles. The signed authorization stays valid until `validBefore`, so the gateway must not settle it later. GO-REF skips settlement when the handler returns a non-2xx status.
- **`settlement_pending`:** the tx was broadcast but the receipt is unknown. It is non-terminal, and `transaction` holds the hash. The caller should reconcile on chain before retrying (SPEC §9, EXACT-EVM Phase 3). The reference resource server retries `/settle` **once**. The facilitator dedupes through a `PendingSettlementStore` keyed by payload (FAC).
- **Facilitator HTTP timeout:** reference default 90 s. A timeout on `/settle` is an **indeterminate outcome**: the facilitator may have settled (FAC). Reference receipt wait defaults: 180 s (TS) / 120 s (Python).
- **Replay safety comes from the chain:** a consumed nonce MUST produce a settlement failure, never a success (EXACT "Replay"). Duplicate `/settle` of the same EIP-3009 payload can therefore move funds at most once.

## 7. Base Sepolia constants

| Constant | Value | Source |
|---|---|---|
| Chain ID | `84532` (`0x14a34`) | live `eth_chainId` on `https://sepolia.base.org` |
| CAIP-2 | `eip155:84532` | SPEC §11.1, NET |
| USDC | `0x036CbD53842c5426634e7929541eC2318f3dCF7e`, 6 decimals | NET table; live `decimals()` = 6 |
| EIP-712 `name` | **`"USDC"`** (not `"USD Coin"`, which is what Base *mainnet* uses) | live `name()`; GO-REF `default_assets.go` |
| EIP-712 `version` | `"2"` | live `version()` |
| DOMAIN_SEPARATOR | `0x71f17a3b2ff373b803d70a5a07c046c1a2bc8e89c09ef722fcb047abe94c9818` | live call; recomputed locally from the values above, and it matches (good codec unit-test vector) |
| Public RPC | `https://sepolia.base.org` (`eth_getLogs` limited to a **200-block range**, observed) | live |
| x402.org signer | `0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf` | live `/supported` |
| USDC faucet | Select USDC and Base Sepolia. | [Circle Testnet Faucet](https://faucet.circle.com/), [setup runbook](testnet-setup.md) |
| ETH faucet | The public facilitator pays gas. A self-hosted facilitator needs testnet ETH for its transaction sender. | [Base testnet faucet list](https://docs.base.org/get-started/get-funds#testnet-base-sepolia) |

## 8. Differences from V1

The sources: `specs/x402-specification-v1.md` and `specs/transports-v1/http.md`.

| Topic | V1 | V2 |
|---|---|---|
| 402 signaling | JSON **body** (`PaymentRequirementsResponse`) | `PAYMENT-REQUIRED` header (base64) |
| Client header | `X-PAYMENT` | `PAYMENT-SIGNATURE` |
| Settlement header | `X-PAYMENT-RESPONSE` | `PAYMENT-RESPONSE` |
| Network id | names (`base-sepolia`) | CAIP-2 (`eip155:84532`) |
| Amount field | `maxAmountRequired` | `amount` |
| Resource info | `resource`, `description`, `mimeType`, `outputSchema` inside each requirement | separate top-level `resource` object (`ResourceInfo`) |
| Payload | top-level `scheme`/`network` | `accepted` = full chosen `PaymentRequirements` |
| Extras | – | `extensions`, `assetTransferMethod`, `paymentFlow`, `settlement_pending`, `/supported.signers` |
| Client validAfter | buffered into the past (**UNVERIFIED** exact value) | `0` in the reference client |

Our codec should reject `x402Version != 2` with `invalid_x402_version`. We are not implementing V1.

## 9. Open questions / validate during implementation

1. **`accepted` matching:** does the facilitator/reference server require `accepted` to deep-equal an `accepts[]` entry, including key order of `extra` and address case? **UNVERIFIED.** Echo the server's object byte-for-byte (keep it as `json.RawMessage`) to be safe.
2. **Address case:** are checksum and lowercase both accepted in `payTo`/`from`? Compare case-insensitively on our side. Emit EIP-55 checksum.
3. **Signature `v`:** confirm the x402.org facilitator accepts v=27/28. Test whether it also accepts 0/1.
4. **`validAfter`:** `0` vs `now-δ`. The reference uses `0`. Confirm x402.org has no clock-skew trouble with our `validBefore`, given its 6 s margin.
5. **`maxTimeoutSeconds` vs `validBefore`:** must `validBefore - now <= maxTimeoutSeconds`? The reference verifier only checks the lower bound. **UNVERIFIED** for other facilitators.
6. **x402.org rate limits / availability SLA:** unknown. Plan a self-facilitation fallback (verify locally + submit with a funded relayer) only if needed.
7. **Settle latency** on Base Sepolia through x402.org, which decides our gateway's upstream timeout budget. Measure it.
8. **Duplicate `/settle` behaviour** for an already-used nonce: we expect `invalid_exact_evm_nonce_already_used` with `success:false`. Check whether it ever returns the original tx hash. **UNVERIFIED.**
9. **`payment-identifier` extension support** on x402.org: `/supported.extensions` currently lists only `builder-code`, `eip2612GasSponsoring`, `erc20ApprovalGasSponsoring`, so the facilitator does **not** advertise it. Use it only between our own buyer and gateway.

## 10. Implications for AgentPay

### Go codec
- Model the wire types as structs with exact JSON tags (`x402Version`, `maxTimeoutSeconds`, `payTo`, `validAfter`, …). Keep amounts and timestamps as `string` on the wire and parse to `*big.Int` with base 10. Use `omitempty` only on optional fields. `transaction` must always be present (empty string allowed).
- Keep `extra` and `extensions` as `map[string]any` / `json.RawMessage` so unknown keys round-trip. Store `accepted` as received.
- Headers: `base64.StdEncoding` + `encoding/json`. Read header names case-insensitively (Go's `http.Header.Get` canonicalises to `Payment-Signature`, which is fine). Cap decoded header size: GO-REF bounds control-plane bytes, and we should cap at around 64 KiB.
- EIP-712: use go-ethereum `signer/core/apitypes.TypedData` + `TypedDataAndHash`, or hand-roll it with `crypto.Keccak256`. Add unit tests that (a) recompute the Base Sepolia `DOMAIN_SEPARATOR` above and (b) recover the spec example signature to `0x857b06519E91e3A54538791bDbb0E22373e36b66`. This was verified during research: hashing the spec example with the Base Sepolia domain (`name "USDC"`, `version "2"`, chainId 84532) and running `crypto.SigToPub` (after `v -= 27`) recovers `0x857b…6b66`. Make it the codec's first golden test.
- Hard-code an allowlist: `(eip155:84532, 0x036C…CF7e, name "USDC", version "2")`. The broker must refuse to sign if the 402's `extra.name/version` or `asset` differ, because a malicious seller could otherwise make us sign for another token or domain. Also enforce `scheme == "exact"`, `assetTransferMethod ∈ {absent, "eip3009"}`, and `paymentFlow ∈ {absent, "authorization"}`.

### Buyer-side idempotency and the deterministic nonce
- The contract only requires `(authorizer, nonce)` to be unique, and the nonce is opaque `bytes32`. Deriving it deterministically is **safe and actually useful**: `nonce = HMAC-SHA256(brokerSecret, "x402-nonce" ‖ chainId ‖ payerAddr ‖ paymentID)`. Use HMAC (or keccak with a secret) so nonces aren't guessable or linkable. The derivation must include the payer address if we ever run multiple keys.
- Benefit: if the broker crashes and re-signs the *same* payment ID, it reproduces the same nonce, and the chain guarantees **at most one** of those authorizations can ever settle. That gives at-most-once spending even across retries with different `validBefore` values.
- Rules that keep it safe: (1) the payment ID must be globally unique and **never reused for different terms** (seller, amount, resource). Persist `(paymentID → payTo, amount, asset, validBefore, nonce)` *before* signing, and refuse to re-sign with different terms. (2) A new logical purchase means a new payment ID. (3) Never derive a nonce from the seller's data alone, because a seller-chosen value could collide with or block our nonce space.
- Persist `validBefore` along with the nonce. `validBefore = now + min(maxTimeoutSeconds, policyMax)`. Keep it short (60–120 s) so the "unknown" window is small.
- Optionally attach `payment-identifier` (PAYID; id 16–128 chars `[A-Za-z0-9_-]`) for our own gateway's response caching. Rules: same id + same payload returns the cached response, and same id + different payload returns **409**.

### Reconciliation (unknown settlement)

The state machine for a reserved payment whose outcome we didn't observe (timeout, `settlement_pending`, crash):

| `authorizationState(payer, nonce)` | now vs `validBefore` | Conclusion | Ledger action |
|---|---|---|---|
| `true` | any | Used **or canceled**. Find the `AuthorizationUsed` log to confirm it was a transfer | post the debit (reservation → spent). Record the tx hash |
| `false` | `now < validBefore` (+ a margin) | still settleable | keep the reservation and poll again later |
| `false` | `now > validBefore + margin` | **can never settle** | release the reservation (void) |

- Use a margin of about 1–2 blocks (Base ≈ 2 s blocks) plus clock skew. Evaluate with the **block timestamp** (`eth_getBlockByNumber("latest").timestamp`), not the local clock, since the contract checks `block.timestamp < validBefore`.
- To get the tx hash: prefer the `transaction` field from `PAYMENT-RESPONSE`/`SettleResponse` (it is present even for `settlement_pending`). Then confirm with `eth_getTransactionReceipt` and check for a `Transfer` + `AuthorizationUsed` log matching our payer and nonce. Scanning logs by topic only works in ≤200-block windows on the public RPC, so record the block at sign time and scan forward from there, or use a provider with larger ranges.
- Optional early kill: before expiry, the payer can submit `cancelAuthorization(payer, nonce, sig)` to void an outstanding authorization. This needs ETH for gas because we'd self-submit, so it is probably out of scope. Short `validBefore` windows are simpler.
- Seller side (our gateway): treat a `/settle` timeout as unknown. Do not re-run the handler. Reconcile with the same `authorizationState` check on the buyer's `from`/`nonce`, and expose the result in the gateway ledger.
