# AgentPay sandbox demo runbook

Use this script to show an agent buying data within a budget, then verify that retries, competing purchases,
and uncertain settlement preserve the ledger and budget invariants. The main rehearsal uses the mock
facilitator. A separate, manual Base Sepolia smoke verifies one on-chain transfer with faucet USDC.

| Path | Runs where | What it needs |
| --- | --- | --- |
| Compose with mock facilitator | Local | Docker Compose, `make`, and the local sandbox admin token for admin calls. |
| kind with plain Helm | Local | Docker, kind, Helm, `kubectl`, both charts and their images, and disposable kind credentials. |
| EKS with Argo CD | Personal AWS account | Authorized access to a personal sandbox account, Terraform, AWS CLI, kubectl, Argo CD, and the released images and charts. |
| Public Base Sepolia smoke | Local, with a public facilitator | Python 3.12, a dedicated agent key, a funded internal budget, and faucet USDC in the agent wallet. |

## 1. Start on Compose

From the repository root, start the mock stack and check the API. Compose publishes the API on host port
`18080` and the gateway on `18081`.

```bash
FACILITATOR=mock make up
curl --fail --silent --show-error http://localhost:18080/readyz
```

Enable the demo runner and run the CLI walkthrough.

```bash
DEMO_MODE=true FACILITATOR=mock make up
make demo
make audit
```

The demo runner defaults to off. It is available only with the mock facilitator.

When the dashboard runs separately, start it in a second terminal with Node 22. Use the token configured by
the local Compose stack to sign in at `http://localhost:3000/demo`. The API must allow the dashboard origin
and bearer authorization through CORS.

```bash
cd apps/web
npm ci
NEXT_PUBLIC_AGENTPAY_API_URL=http://localhost:18080 \
NEXT_PUBLIC_AGENTPAY_DEMO_MODE=true \
NEXT_PUBLIC_AGENTPAY_FACILITATOR=mock npm run dev
```

## 2. Run the demo

In the dashboard, confirm **Reset demo** and use **Run** on each card in the order below, or choose **Run all**
to run them sequentially. Reset pauses the previous demo agent and funds a fresh one through the ledger.
Each scenario then creates its own agent with the budget it needs. Use the facilitator badge to confirm
you are in mock mode before showing the sandbox run.

The documented admin API accepts bodyless POSTs to `/v1/admin/demo/reset` and
`/v1/admin/demo/scenarios/{name}`. A scenario returns a synchronous result with a `run_id`, `agent_id`,
and `checks`; HTTP 200 also covers failed checks. Use `passed` and the individual checks for the verdict.
A second operation during a run gets `409 demo_in_progress`. The API returns `404` if demo mode is off or the named scenario is unavailable. [Demo API contract](api-design.md#34-demo-d-51)

To run the same sequence directly, set `AGENTPAY_ADMIN_TOKEN` in your shell from the sandbox configuration
with shell tracing off. Use Bash, curl, and jq. For kind or EKS port forwarding, change `demo_api` to
`http://localhost:8080`.

```bash
(
  set -euo pipefail
  : "${AGENTPAY_ADMIN_TOKEN:?Set the sandbox admin token before running this block}"
  demo_api=http://localhost:18080

  demo_post() {
    curl --fail-with-body --silent --show-error --max-time 180 \
      --request POST --header "Authorization: Bearer $AGENTPAY_ADMIN_TOKEN" \
      "$demo_api/v1/admin/demo/$1"
  }

  reset_result=$(demo_post reset)
  printf '%s\n' "$reset_result" | jq -e '{agent, budget, policy, previous_agent_id} | select(.agent.id != null)'
  failed=0
  for scenario in research-agent duplicate-retry concurrent-burst settlement-timeout; do
    result=$(demo_post "scenarios/$scenario")
    printf '%s\n' "$result" | jq '{scenario, run_id, agent_id, passed, checks}'
    if ! printf '%s\n' "$result" | jq -e --arg scenario "$scenario" '
      .scenario == $scenario and .passed == true and
      (.checks | length > 0 and all(.[]; .passed == true))
    ' >/dev/null; then
      failed=1
    fi
  done
  exit "$failed"
)
```

[Live 375 px demo evidence](evidence/demo-event-feed-375px.png)

### Scenario script and expected checks

| Scenario | Show | Invariant |
| --- | --- | --- |
| `research-agent` | Three purchases settle for 0.22 USDC. Policy denies the 0.80 USDC premium report before reservation. Inspect one settled payment's ledger and the denial reason. | Policy runs before reservation (D-22). Each ledger entry balances and budget counters match postings (INV-1, INV-2). |
| `duplicate-retry` | Five parallel attempts reuse the same idempotency key and body, followed by a replay after completion. Look for one payment, one charge, and the same result on replay. An in-flight retry may report `request_in_progress`. | At most one transfer per payment (INV-4) and one payment per key (INV-8). |
| `concurrent-burst` | Fifty 0.05 USDC purchases compete for a 0.20 USDC budget. Four settle and 46 are denied for insufficient budget. Check zero overspend and zero reserved after completion. Use the scenario checks for the totals because the feed shows only the latest rows. | Spent plus reserved never exceeds the limit (INV-3). The per-agent demo rate-limit burst leaves room for all 50 attempts (D-51). |
| `settlement-timeout` | The mock facilitator records settlement and drops the response. Open Payment detail while it is `UNKNOWN` and check that 0.05 USDC stays reserved. Wait for the reconciler to confirm `SETTLED` and check that one transfer occurred. | An unknown payment holds its reservation until evidence determines the outcome (INV-7, D-17, D-18), with at most one transfer (INV-4). |

Keep the scenario response or CLI output, a screenshot of the check results, and the audit output from
the same sandbox. Treat a failed check, a missing outcome, or a non-zero audit as a failed rehearsal.
The live feed can lag while the UI waits for the new demo agent to be identified. The final result includes
the authoritative agent ID. [Scenario design](system-design.md#11-demo-scenarios-d-51) · [Audit invariants](testing.md#6-invariant-audit-make-audit)

## 3. Rehearse on kind with plain Helm

Use this path once both charts and their local image builds are in the checkout. It uses the mock
facilitator and a local Docker-backed cluster. Run from a shell targeting the disposable `kind-agentpay`
cluster. Prepare the kind-only Secret described in the deployment guide before installing the charts.

```bash
make kind-up
kubectl config use-context kind-agentpay
make k8s-secrets
make deploy-kind
```

The platform chart starts first. The app chart runs migrations before rollout and its smoke Job checks
readiness and a mock purchase. If invoking Helm directly after the cluster, images, and Secret are ready,
use the same install order and kind values.

```bash
helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm dependency build infra/helm/agentpay-platform
helm upgrade --install agentpay-platform infra/helm/agentpay-platform \
  --kube-context kind-agentpay -n agentpay -f infra/helm/agentpay-platform/values-kind.yaml --wait
helm upgrade --install agentpay infra/helm/agentpay \
  --kube-context kind-agentpay -n agentpay -f infra/helm/agentpay/values-kind.yaml --wait
helm test agentpay --kube-context kind-agentpay -n agentpay
```

Forward the two Services in separate terminals. Open `http://localhost:3000/demo` when the web image
includes the Demo UI and its sandbox settings. Use the kind admin token and the API origin at port
`8080`. Follow the same scenario script and audit the cluster database after the run.

```bash
kubectl --context kind-agentpay -n agentpay port-forward svc/agentpay-api 8080:8080
```

```bash
kubectl --context kind-agentpay -n agentpay port-forward svc/agentpay-web 3000:3000
```

```bash
kubectl --context kind-agentpay -n agentpay exec deploy/agentpay-api -- /usr/local/bin/app audit
```

The deployment guide covers image loading, namespace and Secret setup, Helm hooks, and the separate
Argo CD rehearsal. [kind and Helm deployment](deployment.md#7-kind-rehearsal-make-kind-argocd) · [Secrets, migrations and upgrades](deployment.md#8-secrets-migrations-and-upgrades)

## 4. Rehearse failures on the local sandbox

**Redis outage on Compose.** With the mock runner healthy, stop Redis and run the demo. Expect the
rate limiter to fail open and the Postgres budget guard to keep enforcing the same limit. Restore Redis
even if the run fails. Collect the check output and audit result.

```bash
(
  set -e
  trap 'docker compose -f infra/compose/docker-compose.yml start redis' EXIT
  docker compose -f infra/compose/docker-compose.yml stop redis
  make demo
)
make audit
```

**Worker restart on kind.** First confirm the worker Deployment is healthy. Start `settlement-timeout`.
While the payment is `UNKNOWN`, delete the worker Pod from the disposable kind cluster and wait for
the Deployment to recover.

```bash
kubectl --context kind-agentpay -n agentpay delete pod \
  -l app.kubernetes.io/component=worker
kubectl --context kind-agentpay -n agentpay rollout status deployment/agentpay-worker
```

Expect the replacement worker to resume reconciliation, the outbox backlog to drain, and the scenario
to settle once with a clean audit. If the payment settles before the interruption, record that the fault
missed its window. The failure rehearsals need the consolidated runner and worker wiring. [Redis outage checks](testing.md#53-dependency-outages-redis-nats) · [Worker restart checks](testing.md#55-pod-kills-manual-kind-rehearsal-eks-demo-day)

## 5. Verify one public Base Sepolia payment from the laptop

Use a dedicated local smoke agent. Set its internal sandbox spending budget to cover at least 0.05 USDC
and confirm that its Base Sepolia wallet holds at least 50,000 atomic units of faucet USDC. The faucet
runbook explains how to create the agent, fund both balances, and retain the one-time API key locally.
Keep the same Compose database volume when switching facilitators. [Faucet and wallet setup](testnet-setup.md)

With the smoke agent key set as `AGENTPAY_API_KEY`, opt into public mode for both commands.

```bash
FACILITATOR=public make up
FACILITATOR=public make testnet-smoke
```

The smoke makes one market-data purchase and prints the settlement hash only after confirming the
payment settled for the expected service, amount, asset, and network. On Base Sepolia Basescan, verify
a successful 50,000-unit USDC transfer from the payer to the catalog recipient. Record the settlement
hash separately from the faucet transfer. If settlement is uncertain, inspect the payment history before
trying another smoke. Switch back to `FACILITATOR=mock make up` for further mock rehearsals.

## 6. Optional personal EKS demonstration

The EKS segment is for an operator with permission to use their personal AWS sandbox. Follow the
Terraform bootstrap and Argo CD release flow using the published mock-facilitator sandbox versions.
Check that the platform is Healthy before the app migration and rollout, and that both applications are
Synced and Healthy before port-forwarding the API and web Services. Reuse the admin scenario sequence
and record the audit from the EKS database. The public Base Sepolia smoke remains a separate local step.
[EKS bootstrap and Argo CD](deployment.md#61-bootstrap-order)

## 7. Teardown and recording order

- **Compose** · Stop the dashboard terminal and run `make down` to keep Postgres and NATS data. Use
  `make down V=1` only when you intend to discard the local volumes, including any funded agent identity.
- **kind** · Stop the port-forwards, capture the run and audit output, and run `make kind-down` on the
  disposable sandbox. This deletes the local cluster and its data.
- **Personal EKS** · Capture evidence and follow the `make eks-down` teardown order the same day. Confirm the
  cluster and billable resources are gone in the intended account. [EKS teardown](deployment.md#63-teardown-make-eks-down-d-50-wbs-655)

For a three-minute recording, show `research-agent`, then `concurrent-burst`, then one settled
Payment detail. For a ten-minute walkthrough, add `duplicate-retry`, `settlement-timeout`, one
failure rehearsal, and any separately verified testnet or EKS evidence. Record the result for each
environment separately. Mark WBS 7.1.1 complete only after someone follows the consolidated walkthrough
end to end from a clean clone.
