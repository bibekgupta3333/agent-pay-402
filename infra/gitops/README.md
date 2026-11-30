# AgentPay GitOps manifests

Each environment has a root Application in `argocd` that follows the
environment's `apps/` directory on `main`. The root applies the platform at
wave 0 and the app at wave 1. The shared Argo CD values register the public
Helm OCI repository and let the root wait for child Application health.

The children pin their chart source at `0.6.0` and read their environment's
values from the Git repository on `main`. Kind overrides the locally built
image defaults so GitOps uses the corresponding published GHCR images.
PostgreSQL and NATS claim templates carry prune protection in the platform
chart. The `agentpay` namespace and `agentpay-secrets` are supplied by the
environment bootstrap.

The shared values were validated against the official Argo CD Helm chart
`10.20.0` (Argo CD `v3.6.3`). The chart and image artifacts for `0.6.0` must be
published before these Applications can sync.
