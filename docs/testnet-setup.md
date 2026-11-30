# Base Sepolia faucet setup

Prepare an AgentPay payer wallet for the manual testnet smoke. Use Base Sepolia and faucet USDC only (D-06). The local mock path works without any faucet funds.

| Setting | Value | Reference |
| --- | --- | --- |
| Network | Base Sepolia, chain ID `84532`, x402 network `eip155:84532` | [Base network details](https://docs.base.org/get-started/connect-to-base) |
| Testnet USDC | `0x036CbD53842c5426634e7929541eC2318f3dCF7e`, 6 decimals | [Circle USDC contracts](https://developers.circle.com/stablecoins/usdc-contract-addresses#testnet) |
| Public RPC | `https://sepolia.base.org` | [Base network details](https://docs.base.org/get-started/connect-to-base) |

## Create the payer wallet

From the repository root, start the local stack with Docker Compose and use `curl` and `jq` to create a dedicated test agent. The example uses the token configured by local Compose. Choose a unique agent name if you already have an agent with that name.

```sh
FACILITATOR=mock make up
```

```sh
agent_json=$(curl --fail --silent --show-error \
  -H 'Authorization: Bearer dev-admin-token' \
  -H 'Content-Type: application/json' \
  --data '{"name":"base-sepolia-smoke"}' \
  http://localhost:18080/v1/admin/agents) &&
  payer=$(printf '%s\n' "$agent_json" | jq -er '.wallet_address') &&
  printf 'Payer address: %s\n' "$payer"
```

The API returns HTTP 201 and creates the agent's EOA with an encrypted signing key. The response includes the agent ID at `.agent.id` and the one-time `.api_key`. Disable shell tracing before running these commands. If a later smoke run needs the API key, save it in a local secret store before running `unset agent_json`. Keep the Compose Postgres volume so the same agent can sign for this address.

Fund the agent's internal spending budget as well. This puts $0.05 in the sandbox ledger. Faucet USDC is issued
to the wallet in the next step.

```sh
agent_id=$(printf '%s\n' "$agent_json" | jq -er '.agent.id')
curl --fail --silent --show-error \
  -H 'Authorization: Bearer dev-admin-token' \
  -H 'Idempotency-Key: testnet-smoke-budget' \
  -H 'Content-Type: application/json' \
  --data '{"amount":"50000"}' \
  "http://localhost:18080/v1/admin/agents/$agent_id/fund"
```

## Request testnet USDC

1. Open the [Circle Testnet Faucet](https://faucet.circle.com/), choose **USDC** and **Base Sepolia**, then paste the payer's public `wallet_address` into the destination field. The faucet needs only the public address. Keep private keys, seed phrases, API keys and admin tokens out of the faucet and any evidence you share.
2. Verify the network and destination, then submit one request when ready to fund the wallet. Circle publishes its current allowance and cooldown in the faucet FAQ. If the faucet reports a limit, wait for the cooldown and check the address for a pending or confirmed transfer before retrying.
3. Skip the ETH faucet for this payer. AgentPay signs an EIP-3009 authorization and the public facilitator submits the transaction and pays gas. If you later operate your own facilitator, use a Base Sepolia ETH faucet for its transaction sender. [Base testnet faucet list](https://docs.base.org/get-started/get-funds#testnet-base-sepolia)

## Verify the balance

Search for the payer address on [Base Sepolia Basescan](https://sepolia.basescan.org/) and open its token holdings and ERC-20 transfers. Confirm the incoming transfer succeeded, the recipient is the payer address, and the USDC contract matches the table above. Confirm the current token balance covers the planned market-data purchase of `50000` atomic units (0.05 USDC). If Basescan is unavailable, search for the same address on [Base Sepolia Blockscout](https://base-sepolia.blockscout.com/).

If the balance is zero, check the faucet transfer status, the destination and the network. If a token named USDC appears with a different contract, check the Circle contract before proceeding. Record the public payer address, faucet transaction hash, and confirmed balance when the funding step is complete.

## Hand off to the testnet smoke

Start or recreate the local stack with `FACILITATOR=public make up`. With the funded agent's key in
`AGENTPAY_API_KEY`, run `FACILITATOR=public make testnet-smoke`. The target checks that the local Compose container
uses public mode. It submits one purchase and prints the settlement hash on success. The faucet transfer and the
payment settlement have separate transaction hashes. [Testing guide](testing.md#11-testnet-smoke-test-manual)
