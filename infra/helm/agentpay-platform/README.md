# AgentPay platform chart

The chart exposes `agentpay-postgres:5432`, `agentpay-redis:6379`, and
`agentpay-nats:4222` in the release namespace. Install one platform release per
namespace. In-cluster Postgres reads `POSTGRES_PASSWORD` from the existing
`agentpay-secrets` Secret. With `postgres.external.enabled=true`, the app must
supply its external database endpoint and credentials.

Build the pinned NATS dependency before linting or rendering from source:

```sh
helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm dependency build infra/helm/agentpay-platform
```

The kind and EKS values select their respective StorageClasses for both PVCs.
The Postgres CronJob writes custom-format archives in `backups/` on its PVC.
