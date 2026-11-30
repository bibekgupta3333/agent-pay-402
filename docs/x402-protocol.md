# x402 V2 Protocol Reference (for AgentPay)

> Scope: x402 **V2** over HTTP, `exact` with EIP-3009, and Base Sepolia USDC. AgentPay behavior reflects
> M1 on `feat/gateway` (`e9e46cc`). See [the API design](api-design.md#4-seller-gateway-8081) for gateway status codes.
> Upstream protocol references and on-chain observations are from the November 2026 research.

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
    S->>S: match resource and terms, claim payer and nonce
    S->>F: POST /verify {x402Version, paymentPayload, paymentRequirements}
    F->>B: eth_call checks (sig, balance, authorizationState, simulate)
    F-->>S: {isValid:true, payer}
    S->>S: execute protected handler
    S->>F: POST /settle {same body}
    F->>B: transferWithAuthorization(...) (facilitator pays gas)
    B-->>F: receipt
    F-->>S: {success:true, transaction, network, payer}
    S-->>C: Upstream 2xx + body + PAYMENT-RESPONSE: base64(SettlementResponse)
```

A verification rejection returns `402` with a fresh `PAYMENT-REQUIRED`. A facilitator verification error
returns `503`. The gateway skips settlement on upstream failure and returns `502`. After an upstream
`2xx`, a failed or uncertain settlement returns `402` with a failure `PAYMENT-RESPONSE` when the gateway
can encode a valid one. See §6 for timeout and replay behavior.

## 2. HTTP headers

All three headers carry **base64-encoded JSON** (HTTP "Header Summary").

| Header | Direction | Payload | When |
|---|---|---|---|
| `PAYMENT-REQUIRED` | Server → Client | `PaymentRequired` | On a `402` (unpaid, or verify failed) |
| `PAYMENT-SIGNATURE` | Client → Server | `PaymentPayload` | On the paid retry of the same request |
| `PAYMENT-RESPONSE` | Server → Client | `SettlementResponse` | On the final response: upstream `2xx` on success, `402` with a valid settlement failure header |

- **Base64 alphabet:** the spec just says "base64". The reference Go code uses `base64.StdEncoding`, which is the standard alphabet **with `=` padding** (GO-REF `go/http/client.go`, `server.go`), and the spec's example header ends in `=`. AgentPay emits `StdEncoding` and accepts standard and URL-safe inputs with or without padding.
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
| `resource` | `ResourceInfo` | – in SPEC | AgentPay’s gateway requires the echoed `resource.url` to exactly match the challenge URL, including the query string |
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
| `transaction` | string | ✓ | Tx hash when known. AgentPay requires a full 32-byte hex hash on success or `settlement_pending`. An empty string on other failures can also mean the broadcast outcome is unknown |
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
An example settlement failure is a `402` whose `PAYMENT-RESPONSE` decodes to `{"success":false,"errorReason":"insufficient_funds","transaction":"","network":"eip155:84532","payer":"0x857b…"}` (HTTP).

During the original Base Sepolia check, `authorizationState(0x857b…6b66, 0xf374…3480)` returned `true`.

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

`/verify` is read-only (SPEC §7.1). AgentPay calls `/settle` once per verified request with a successful
upstream response. The HTTP client defaults to 10 s for `/verify`, 20 s for `/settle`, and 5 s for `/supported`.

**Error reasons.** Core list (SPEC §9): `insufficient_funds`, `invalid_exact_evm_payload_authorization_valid_after`, `…_valid_before`, `…_value_mismatch`, `invalid_exact_evm_payload_signature`, `invalid_exact_evm_payload_recipient_mismatch`, `invalid_network`, `invalid_payload`, `invalid_payment_requirements`, `invalid_scheme`, `unsupported_scheme`, `invalid_x402_version`, `invalid_transaction_state`, `unexpected_verify_error`, `unexpected_settle_error`, `settlement_pending` (non-terminal).

The reference EVM facilitator emits more codes, e.g. `invalid_exact_evm_nonce_already_used`, `invalid_exact_evm_insufficient_balance`, `invalid_exact_evm_signature`, `invalid_exact_evm_non_canonical_signature`, `invalid_exact_evm_token_name_mismatch`, `invalid_exact_evm_token_version_mismatch`, `invalid_exact_evm_transaction_simulation_failed`, `invalid_exact_evm_transaction_failed`, `invalid_exact_evm_transfer_event_mismatch` (GO-REF `exact/facilitator/errors.go`). Preserve unknown codes as opaque reasons. M1 records a failure header on the signed gateway response as an uncertain purchase outcome. `missing_parameters` was observed live.

**Public testnet facilitator: `https://x402.org/facilitator`.** It is the reference `DefaultFacilitatorURL` (GO-REF). NET says it is "Testnet only", with requirements "None", and that it "requires no setup". Live `GET https://x402.org/facilitator/supported` (2026-11-28, no API key) returned `{"x402Version":2,"scheme":"exact","network":"eip155:84532"}` among others, signer `eip155:* → 0xd407e409E34E0b9afb99EcCeb609bDbcD5e7f1bf`, and v1 `base-sepolia`. FAC warns not to use it for mainnet. Rate limits are **UNVERIFIED**. Re-validated 2026-11-29 (HTTP 200, no API key): the v2 `exact`/`eip155:84532` kind and the same signer are listed; the response is saved in `memory.md`, and a trimmed copy is the test fixture `apps/backend/internal/facilitator/testdata/supported_x402org.json`. AgentPay defaults to `FACILITATOR=mock` with `http://mockfacilitator:9002`. Setting `FACILITATOR=public`
selects `https://x402.org/facilitator` by default and requires an HTTPS URL. `FACILITATOR_URL` overrides the mode’s default.

## 6. Settlement ordering, failures, timeouts

The upstream x402 `authorization` flow runs verify → handler → settle → respond (SPEC §6.1, EXACT).
AgentPay supports this flow with EIP-3009. Its gateway claims the lowercase payer and nonce in Postgres
before verification. It attempts to release the claim if forwarding never starts and retains it once the
upstream call is attempted, including timeouts, unreadable responses and non-2xx results. A duplicate claim
gets a fresh `PAYMENT-REQUIRED` with `error: "payment_already_used"`.

A non-2xx or unreadable upstream response skips settlement. The gateway buffers a successful upstream
response and sends it only after receiving a valid settlement success. A failed settlement can return
`settlement_pending` with a transaction hash. A settlement call error returns `unexpected_settle_error`.
The gateway makes no second settlement call, including on `settlement_pending`, and it withholds the
upstream body on either outcome. This prevents a retry from running the resource again through the same
payer and nonce. On chain, a consumed nonce also prevents a second transfer for that authorization.

A settlement timeout can follow broadcast. The broker records `UNKNOWN` on a paid response with a failure
header, or when it cannot establish settlement after submission, and preserves a decoded transaction hash
when available. A `402` without `PAYMENT-RESPONSE` is handled as a pre-forward rejection. The broker makes
no automatic signed retry.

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

AgentPay’s codec rejects other versions with `ErrVersion`. On the gateway, an unsupported version in `PAYMENT-SIGNATURE` returns `400 invalid_request`.

## 9. Matching rules and external interoperability

1. **`accepted` matching.** The gateway compares scheme, network, asset, amount, recipient, timeout
   and the whole `extra` object. The broker echoes the selected requirement, preserving unknown
   requirement and extra keys. JSON property order is immaterial for the known fields.
2. **Address case.** The gateway compares the asset and recipient case-insensitively. The catalog
   stores lowercase addresses and the buyer emits checksum addresses for the signed payer and recipient.
3. **Signature `v`.** The buyer emits 27/28 and the mock facilitator expects 27/28.
4. **`validAfter`.** The buyer backdates it by one second. The gateway requires `validAfter <= now`.
5. **`maxTimeoutSeconds` and `validBefore`.** The broker signs for a positive advertised timeout of
   at most five minutes. The gateway requires at least six seconds left and allows up to
   `maxTimeoutSeconds + 5` seconds left for clock skew.

Public-facilitator rate limits, settle latency and behavior with recovery IDs 0/1 remain unverified
here. The M1 gateway relies on its Postgres nonce claim for replay protection.

## 10. AgentPay implementation

### Go codec and signer

- `internal/x402` encodes the typed JSON in §3. It caps encoded header input at 64 KiB before
  decoding and rejects duplicate keys, case variants of declared keys and trailing JSON data.
  Amounts and authorization timestamps use decimal strings on the wire.
- `DecodeRequired` retains supported `exact` entries in the offered order for `eip155:84532`
  and the expected asset. It accepts an absent or `eip3009` transfer method and an absent or
  `authorization` flow. The broker matches amount, asset, network and recipient to the catalog
  before signing.
- The `internal/evm` domain and the signer pin Base Sepolia USDC to the chain ID, token contract,
  `name: "USDC"` and `version: "2"` in §7. The signer hashes the EIP-712 domain and EIP-3009
  authorization with go-ethereum Keccak helpers and emits a 65-byte signature with `v` of 27 or 28.
- `extra`, `extensions` and the accepted requirement retain supported extension data as JSON.
  The codec requires the Base Sepolia network and a valid transaction hash for success or
  `settlement_pending`.

### Buyer-side idempotency and nonces

The broker generates a random 32-byte nonce for each authorization. M1 persists the
`purchase_requests` row and idempotency claim before signing. A same-key retry either reports
`PENDING` as in progress or replays the existing `SETTLED` or `UNKNOWN` purchase. A pre-forward
rejection handled under [the API idempotency rules](api-design.md#14-idempotency-d-15) allows
a new attempt. Persisted authorization resumption and D-16’s deterministic nonce belong to the later payment design.

### Reconciliation (unknown settlement)

This is the planned reconciliation model for reserved payments (D-18). M1 records `UNKNOWN` and any
known payer or transaction hash. Reconciliation and ledger posting are planned.

| `authorizationState(payer, nonce)` | now vs `validBefore` | Conclusion | Ledger action |
|---|---|---|---|
| `true` | any | Used or canceled. Check the logs for the corresponding transfer or cancellation | Post the debit and record the tx hash only after confirming the transfer. Release the reservation on confirmed cancellation |
| `false` | `now < validBefore` (+ a margin) | still settleable | keep the reservation and poll again later |
| `false` | `now > validBefore + margin` | **can never settle** | release the reservation (void) |

- Use a margin of about 1–2 blocks (Base ≈ 2 s blocks) plus clock skew. Evaluate with the **block timestamp** (`eth_getBlockByNumber("latest").timestamp`), not the local clock, since the contract checks `block.timestamp < validBefore`.
- To get the tx hash: prefer the `transaction` field from `PAYMENT-RESPONSE`/`SettleResponse` (it is present even for `settlement_pending`). Then confirm with `eth_getTransactionReceipt` and check for a `Transfer` + `AuthorizationUsed` log matching our payer and nonce. Scanning logs by topic only works in ≤200-block windows on the public RPC, so record the block at sign time and scan forward from there, or use a provider with larger ranges.
- Optional early kill: before expiry, the payer can submit `cancelAuthorization(payer, nonce, sig)` to void an outstanding authorization. This needs ETH for gas because we'd self-submit, so it is probably out of scope. Short `validBefore` windows are simpler.
- A future gateway ledger can reconcile using the buyer’s `from` and `nonce`. The M1 gateway retains
  the nonce claim after a timeout and returns the settlement failure response described in §6.
