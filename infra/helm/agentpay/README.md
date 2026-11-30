# AgentPay application chart

The platform Services must already be available. `platform.redisURL` and
`platform.natsURL` default to the platform chart's Services. The existing
`agentpay-secrets` Secret supplies `DATABASE_URL`, `AGENTPAY_ADMIN_TOKEN`, and
`AGENTPAY_MASTER_KEY`. Use `DATABASE_URL` to select either in-cluster or
external PostgreSQL. Set `gatewayPublicURL` to the reachable gateway URL if
you enable ingress.

Kind uses locally loaded `agentpay-*:dev` images. The default and EKS values
use GHCR images and default their tags to the chart's `appVersion`. The web
image should serve port 3000 and keep its writable Next.js cache at
`web.cachePath`.

The migration Job uses the same image as the API, gateway, and worker. It
runs before install and upgrade with Helm and in PreSync with Argo CD.
The worker exposes HTTP health checks and metrics on port 8082.

The Helm test checks API and gateway readiness. The PostSync Job also creates
and funds a smoke agent and makes one mock purchase when both demo mode and the
bundled mock facilitator are enabled. The chart supports the mock facilitator
in cluster. The seeded merchant catalog resolves the Service at
`demo-merchant:9001`.
