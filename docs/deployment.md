# AgentPay Deployment

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[testing.md](testing.md), [implementation-roadmap.md](implementation-roadmap.md) (M6).

One image (`agentpayd`, D-01) runs as three Deployments (`api`, `gateway`, `worker`). Everything ships as **one
umbrella Helm chart** (D-44) stored with the images in **GHCR** (D-45). The same chart runs on kind and on a
**one-node Spot EKS cluster** (D-46) that exists only while a demo runs. Money correctness lives only in Postgres
(D-12); Redis and NATS can disappear without losing a cent (D-42, D-43).

## 1. Environments

| | compose (inner loop, D-36) | kind (cluster loop, D-44) | EKS (demo, D-46) |
|---|---|---|---|
| Start | `make up` | `make kind-up deploy-kind` | `make eks-up deploy-eks` |
| `agentpayd` | `agentpayd all` (one process) | 3 Deployments: `api`, `gateway`, `worker` | same as kind |
| Postgres 16 | container, named volume | chart StatefulSet, `standard` StorageClass | chart StatefulSet, gp3 5 GiB (or RDS, D-47) |
| Redis 7 | container | chart Deployment, no volume | same as kind |
| NATS JetStream | container, file store | official `nats` subchart, 1 GiB PVC | same, gp3 1 GiB |
| `web`, `demo-merchant` | containers | Deployments | Deployments |
| `mockfacilitator` | on (`FACILITATOR=mock`) | on | off by default (`FACILITATOR=public`) |
| Grafana / Tempo / Prometheus | yes (M7, D-34) | from compose, scraping via port-forward | **no** (D-34) |
| Images | built locally | built locally, `kind load` | `ghcr.io/bibekgupta3333/agentpay-*:X.Y.Z` |
| Access | `localhost` ports | `kubectl port-forward` | `kubectl port-forward`; optional ALB (`ingress.enabled`) |
| Cost | 0 | 0 | ≈ USD 0.12/h while it exists (§5.3) |

## 2. Kubernetes topology

```mermaid
flowchart LR
    subgraph NS["namespace agentpay (release agentpay)"]
        ING["Ingress (ALB)<br/>optional"]
        subgraph App["agentpayd image (D-01)"]
            API["Deployment api<br/>:8080 /v1, /v1/admin"]
            GW["Deployment gateway<br/>:8081 x402"]
            WK["Deployment worker<br/>replicas 1 + advisory lock"]
        end
        WEB["Deployment web :3000"]
        DM["Deployment demo-merchant :9001"]
        MF["Deployment mockfacilitator :9002<br/>optional"]
        RD["Deployment redis :6379<br/>no volume"]
        PG[("StatefulSet postgres :5432<br/>PVC 5 GiB")]
        NATS[("nats (official chart)<br/>JetStream file store, PVC 1 GiB")]
        MIG["Job migrate<br/>hook: post-install, pre-upgrade"]
        DUMP["CronJob pg-dump<br/>nightly"]
    end
    EXT["Public facilitator,<br/>Base Sepolia RPC"]

    ING -.-> API & GW & WEB
    WEB --> API
    API --> PG & RD
    API -->|"broker → seller"| GW
    GW --> PG & DM
    GW -->|verify / settle| MF
    GW -.-> EXT
    WK --> PG & NATS & RD
    WK -. reconciler, webhooks .-> EXT
    MIG --> PG
    DUMP --> PG
```

Every box has a `ClusterIP` Service named `agentpay-<component>` (Postgres also gets a headless one for the
StatefulSet). Only `api` writes the outbox; only `worker` talks to NATS (relay, consumers, D-25, D-43) and owns
the JetStream stream (`AGENTPAY_EVENTS`, created idempotently on start). The payment path never waits on NATS.

## 3. Umbrella chart (D-44)

```text
deploy/helm/agentpay/
├── Chart.yaml              # name agentpay; version = appVersion = git tag (D-45)
├── Chart.lock              # pins nats; charts/ is vendored by `helm dependency build` (gitignored)
├── values.yaml             # minimal defaults (below)
├── values-kind.yaml        # local images, pullPolicy Never, mockfacilitator on, StorageClass standard
├── values-eks.yaml         # GHCR images, StorageClass gp3, FACILITATOR=public, ingress off
├── values.schema.json      # rejects missing requests/limits, empty image tags, unknown top-level keys
└── templates/
    ├── _helpers.tpl        # names, labels, image ref, podSecurityContext, envFrom secret + configmap
    ├── NOTES.txt           # port-forward commands, how to read the admin token
    ├── configmap.yaml      # non-secret config shared by all agentpayd modes
    ├── api/            {deployment,service}.yaml
    ├── gateway/        {deployment,service}.yaml
    ├── worker/         {deployment,service}.yaml      # service = metrics only
    ├── web/            {deployment,service}.yaml
    ├── demo-merchant/  {deployment,service}.yaml
    ├── mockfacilitator/{deployment,service}.yaml      # {{ if .Values.mockfacilitator.enabled }}
    ├── redis/          {deployment,service}.yaml
    ├── postgres/       {statefulset,service,cronjob-pgdump}.yaml   # skipped if postgres.external.enabled
    ├── migrate/        job.yaml
    ├── ingress.yaml                                   # {{ if .Values.ingress.enabled }}
    └── tests/          smoke.yaml                     # `helm test`: /readyz on api + gateway
```

```yaml
# Chart.yaml
apiVersion: v2
name: agentpay
version: 0.6.0          # overwritten by `helm package --version` in CI
appVersion: "0.6.0"
dependencies:
  - name: nats
    version: 1.2.6       # exact pin; bumped only by PR
    repository: https://nats-io.github.io/k8s/helm/charts/
```

### 3.1 values.yaml (abridged)

```yaml
image: { registry: ghcr.io/bibekgupta3333, tag: "", pullPolicy: IfNotPresent }   # tag defaults to appVersion
podSecurityContext: { runAsNonRoot: true, runAsUser: 65532, fsGroup: 65532, seccompProfile: { type: RuntimeDefault } }
securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { drop: [ALL] } }
probes:                                   # agentpayd modes; web/demo-merchant use GET /
  liveness:  { httpGet: { path: /livez },  periodSeconds: 10, failureThreshold: 3 }
  readiness: { httpGet: { path: /readyz }, periodSeconds: 5,  failureThreshold: 2 }

api:     { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
gateway: { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
worker:
  replicas: 1                             # schema: const 1
  strategy: Recreate                      # old pod is gone before the new one starts
  resources: { requests: { cpu: 50m,  memory: 96Mi },  limits: { cpu: 250m, memory: 192Mi } }
web:             { resources: { requests: { cpu: 100m, memory: 192Mi }, limits: { cpu: 500m, memory: 384Mi } } }
demoMerchant:    { resources: { requests: { cpu: 25m,  memory: 32Mi },  limits: { cpu: 100m, memory: 64Mi } } }
mockfacilitator: { enabled: false, resources: { requests: { cpu: 25m, memory: 32Mi }, limits: { cpu: 100m, memory: 64Mi } } }
redis:                                    # redis:7-alpine, --save "" --appendonly no --maxmemory 64mb allkeys-lru
  resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 200m, memory: 128Mi } }
postgres:                                 # postgres:16-alpine, uid 70, probe pg_isready
  external: { enabled: false }            # true ⇒ DATABASE_URL points at RDS db.t4g.micro (D-47)
  storage: { size: 5Gi, storageClassName: "" }
  resources: { requests: { cpu: 200m, memory: 384Mi }, limits: { cpu: "1", memory: 768Mi } }
  backup: { schedule: "15 0 * * *", keep: 7 }   # pg_dump to the Postgres PVC, subPath backups/ (podAffinity to postgres)
nats:                                     # official chart values (D-43)
  config:
    cluster: { enabled: false }
    jetstream: { enabled: true, fileStore: { pvc: { size: 1Gi } } }
  container: { merge: { resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 250m, memory: 256Mi } } } }
  reloader: { enabled: false }
  natsBox: { enabled: false }             # no extra pod
ingress: { enabled: false, className: alb }
secrets: { name: agentpay-secrets }       # created out of band (D-48), only referenced
```

| Pod | CPU request | Memory request |
|-----|------------:|---------------:|
| api | 100m | 128 Mi |
| gateway | 100m | 128 Mi |
| worker | 50m | 96 Mi |
| web | 100m | 192 Mi |
| demo-merchant | 25m | 32 Mi |
| mockfacilitator (optional) | 25m | 32 Mi |
| redis | 50m | 64 Mi |
| postgres | 200m | 384 Mi |
| nats | 50m | 64 Mi |
| **Steady state, all on** | **700m** | **1120 Mi (≈ 1.1 GiB)** |
| + migrate Job / pg-dump CronJob (transient, 50m / 64 Mi each) | 800m peak | 1248 Mi peak |

Within the D-46 budget of ~1.2 vCPU / 2 GiB, leaving room on a `t4g.medium` (≈ 1.9 vCPU / 3.3 GiB allocatable)
for `aws-node`, `kube-proxy`, CoreDNS and the EBS CSI driver.

Security: every pod runs non-root with a read-only root filesystem (`web` gets an `emptyDir` on `/tmp` and
`.next/cache`; Postgres and Redis use their image's own non-root uid). No pod mounts the service-account token
(`automountServiceAccountToken: false`).

**Worker is a singleton.** `replicas: 1` + `strategy: Recreate` keeps one pod. As a second guard the worker takes
`pg_try_advisory_lock(hashtext('agentpay-worker'))` on a dedicated connection at start; without the lock it
idles and `/readyz` reports `standby`. The lock dies with the connection, so a killed pod frees it at once. The
relay and webhook consumer are safe with two instances anyway (`SKIP LOCKED`, dedupe on `event_id`); the lock
protects the reconciler and restart sweep, which assume one owner (D-17, D-18).

**Probes and dependencies.** `/readyz` checks Postgres and applied migrations only. Redis is not in readiness
(it fails open, D-42); NATS outage only grows the outbox (D-35), so the worker stays ready and exports
`agentpay_outbox_lag_seconds`.

## 4. Chart and image store (D-45)

| Artifact | Reference | Version |
|----------|-----------|---------|
| `agentpayd` (api, gateway, worker) | `ghcr.io/bibekgupta3333/agentpay-agentpayd` | `X.Y.Z` + `sha-<short>` |
| Dashboard / merchant / fake | `ghcr.io/bibekgupta3333/agentpay-{web,demo-merchant,mockfacilitator}` | same |
| Chart | `oci://ghcr.io/bibekgupta3333/charts/agentpay` | `X.Y.Z` (= `appVersion`) |

Git tag `vX.Y.Z` is the single version: images, chart `version` and `appVersion` all equal `X.Y.Z`. Chart
versions are immutable; a fix is a new patch tag.

```bash
# images (multi-arch so arm64 Graviton nodes and amd64 laptops both work, D-46)
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ghcr.io/bibekgupta3333/agentpay-agentpayd:0.6.0 --push -f cmd/agentpayd/Dockerfile .

# chart
helm dependency build deploy/helm/agentpay
helm package deploy/helm/agentpay --version 0.6.0 --app-version 0.6.0 -d dist/
echo "$GHCR_TOKEN" | helm registry login ghcr.io -u bibekgupta3333 --password-stdin
helm push dist/agentpay-0.6.0.tgz oci://ghcr.io/bibekgupta3333/charts

# install / upgrade / rollback: always a pinned version
helm upgrade --install agentpay oci://ghcr.io/bibekgupta3333/charts/agentpay --version 0.6.0 \
  -n agentpay --create-namespace -f values-eks.yaml --wait --timeout 10m
helm history agentpay -n agentpay
helm rollback agentpay 3 -n agentpay --wait
```

```mermaid
flowchart LR
    T["git tag v0.6.0"] --> CI["CI: lint, test, helm lint, kubeconform (D-37)"]
    CI --> IMG["buildx amd64+arm64<br/>push 4 images to GHCR"]
    IMG --> CH["helm package --version 0.6.0<br/>helm push oci://ghcr.io/.../charts"]
    CH --> REL["GitHub release notes<br/>(chart version, image digests)"]
```

The chart is pushed **after** the images, so a published chart never points at a missing tag. CI logs in with
`GITHUB_TOKEN` (`packages: write`); the GHCR packages are set to public once by hand. **ECR alternative:** the
same commands with `<acct>.dkr.ecr.<region>.amazonaws.com` (`aws ecr get-login-password | helm registry login`),
if the registry must be private; nodes then need `AmazonEC2ContainerRegistryReadOnly`.

**Rollback and migrations.** Migrations are forward-only, so every migration is additive (expand now, contract in
a later release). `helm rollback` then runs older pods against a newer schema safely; it never rolls the schema back.

## 5. EKS via Terraform (D-46)

```text
deploy/terraform/eks/
├── versions.tf      # terraform >= 1.9, aws + kubernetes providers pinned; local state (sandbox)
├── variables.tf     outputs.tf     terraform.tfvars.example
├── vpc.tf           # VPC /16, 2 public subnets (EKS needs 2 AZs), IGW, route table; no NAT, no private subnets
├── eks.tf           # cluster, IAM role, public endpoint limited to api_allowed_cidrs, control-plane logs off
├── nodegroup.tf     # 1 managed group: t4g.medium, SPOT, min 1 / max 2 / desired 1, ONE subnet (one AZ)
├── addons.tf        # vpc-cni (prefix delegation on), coredns, kube-proxy, aws-ebs-csi-driver (controller replicas 1)
├── storage.tf       # StorageClass gp3 (default, WaitForFirstConsumer, reclaim Delete); unset gp2 default
└── lb-controller.tf # count = var.enable_ingress ? 1 : 0: IRSA role + AWS Load Balancer Controller release
```

Design notes:

- **Public subnets, no NAT.** Nodes get public IPs to pull from GHCR and reach the facilitator/RPC; their security
  group allows no inbound from the internet. Saves the ~USD 33/month NAT gateway (D-07).
- **One AZ for nodes.** EBS volumes are zonal; keeping the node group in one subnet means a replaced Spot node can
  always reattach the Postgres and NATS volumes. Multi-AZ HA is out of scope (D-07).
- **Max pods.** A `t4g.medium` allows only 17 pods with the default VPC CNI; system pods plus ours come close.
  Prefix delegation (set on the addon before the node group is created) raises it to 110 at no cost.
- **EBS CSI IAM.** `AmazonEBSCSIDriverPolicy` is attached to the node role: no OIDC/IRSA pods for a sandbox. IRSA is
  used only by the optional Load Balancer Controller.

| Variable | Default | Output |
|----------|---------|--------|
| `region` | `us-east-1` | `cluster_name` |
| `cluster_name` | `agentpay` | `cluster_endpoint` |
| `cluster_version` | current standard-support version (avoid extended-support fees) | `kubeconfig_command` |
| `node_instance_type` / `capacity_type` | `t4g.medium` / `SPOT` | `node_group_name` |
| `node_min` / `node_max` / `node_desired` | `1` / `2` / `1` | `storage_class` (`gp3`) |
| `api_allowed_cidrs` | your IP `/32` | `vpc_id` |
| `enable_ingress` | `false` | `lb_controller_enabled` |

### 5.1 Workflow

```bash
make eks-up        # terraform -chdir=deploy/terraform/eks apply; aws eks update-kubeconfig --name agentpay
make k8s-secrets   # agentpay-secrets from .env (§6)
make deploy-eks    # helm upgrade --install ... --version $(VERSION) -f values-eks.yaml --wait
kubectl -n agentpay port-forward svc/agentpay-web 3000:3000      # dashboard
make eks-down      # helm uninstall (deletes ALB + PVCs first), then terraform destroy
```

`eks-down` uninstalls the release and deletes the namespace's PVCs **before** `terraform destroy`: an ALB or
EBS volume created from inside the cluster is not in Terraform state and would otherwise block VPC deletion or
keep billing. Check `aws ec2 describe-volumes --filters Name=tag:kubernetes.io/cluster/agentpay,Values=owned`
afterwards.

### 5.2 Destroy after the demo

The control plane bills by the hour whether or not anything runs. Bring the cluster up for a demo or the M7 run,
capture evidence (`make audit`, k6 summary, screenshots), then `make eks-down` the same day. Testnet data is
disposable; keep a `pg_dump` locally if you want the history (`kubectl cp` from the backup directory).

### 5.3 Cost (estimate)

Rough **estimate** for `us-east-1`, on-demand list prices as of late 2026; Spot prices move. Check the AWS pricing
pages before relying on it.

| Item | ≈ USD / hour | ≈ USD / 30 days if left on |
|------|-------------:|---------------------------:|
| EKS control plane (standard support) | 0.10 | 73 |
| 1 × `t4g.medium` Spot (on-demand ≈ 0.034) | 0.01–0.015 | 8–11 |
| Node public IPv4 address | 0.005 | 3.6 |
| gp3: 20 GiB node root + 5 GiB Postgres + 1 GiB NATS | ≈ 0.003 | ≈ 2 |
| NAT gateway / ALB / CloudWatch control-plane logs | 0 (not created by default) | 0 |
| **Total** | **≈ 0.12** | **≈ 87–90** |
| Optional ALB (`enable_ingress`) | + ≈ 0.025 + LCU | + ≈ 18 |

A 4-hour demo costs roughly USD 0.50. Forgetting `make eks-down` for a month costs ~USD 90.

## 6. Secrets, migrations and upgrades

**Secrets (D-48).** `make k8s-secrets` builds `agentpay-secrets` from the git-ignored `.env`:

```bash
kubectl -n agentpay create secret generic agentpay-secrets --from-env-file=.env.k8s \
  --dry-run=client -o yaml | kubectl apply -f -
# keys: DATABASE_URL, AGENTPAY_ADMIN_TOKEN, WALLET_MASTER_KEY, WEBHOOK_SIGNING_SECRET, POSTGRES_PASSWORD
```

`.env.k8s` is derived from `.env` by the Make target (only those keys). The chart reads the Secret through
`envFrom`/`secretKeyRef` and never renders secret values; `values*.yaml` contain no secrets. `POSTGRES_PASSWORD`
is the in-cluster Postgres superuser password (the same one embedded in `DATABASE_URL`).

**Migrations.** `templates/migrate/job.yaml` runs `agentpayd migrate` with
`helm.sh/hook: post-install,pre-upgrade` (D-44), `hook-weight: "-5"`, `hook-delete-policy: before-hook-creation,hook-succeeded`,
`backoffLimit: 2`. A failed migration fails the `helm upgrade` before any pod is replaced. Pods also refuse
traffic until migrations are applied (`/readyz`), so a skipped hook cannot serve a stale schema.

> **Fresh install:** the hook is `post-install` because the chart's own Postgres StatefulSet must exist before
> migrations can run; app pods stay unready until the Job finishes. Upgrades migrate *before* pods are replaced.

**Upgrade order** (one `helm upgrade`): `migrate` hook → `nats` subchart (StatefulSet, only on a pinned bump) →
`api`, `gateway`, `web`, `demo-merchant` roll (`maxUnavailable: 0`, `maxSurge: 1`) → `worker` recreated (a few
seconds without relay/webhooks; the outbox absorbs it) → `helm test` smoke. Postgres and Redis images change only
on a deliberate values change; a Postgres major upgrade is dump/restore, never an in-place `helm upgrade`.

**Python agent against the cluster.** The broker reaches the gateway by cluster DNS (`http://agentpay-gateway:8081`),
so the agent only needs the API:

```bash
kubectl -n agentpay port-forward svc/agentpay-api 8080:8080 &
AGENTPAY_URL=http://localhost:8080 AGENTPAY_API_KEY=apk_test_... python -m agent.research "NVDA outlook"
kubectl -n agentpay port-forward svc/agentpay-gateway 8081:8081   # only for direct x402 clients
```

## 7. Observability on Kubernetes (D-34)

| Signal | kind | EKS |
|--------|------|-----|
| Logs (`slog` JSON) | `kubectl logs -l app.kubernetes.io/part-of=agentpay` | same; no log shipping |
| Metrics `/metrics` | compose Prometheus scrapes port-forwarded `api`/`gateway`/`worker` | on demand: `kubectl port-forward` + local Prometheus |
| Traces (M7) | OTLP → local Tempo (compose) | off by default (`otel.endpoint: ""`); M7 points it at the local Tempo for the tracing run |
| Dashboards | local Grafana | local Grafana (same dashboards, port-forwarded targets) |

No Prometheus, Grafana or Tempo pods run in the cluster: that keeps the node at one `t4g.medium`.

## 8. Make targets

| Target | Does |
|--------|------|
| `make kind-up` | `kind create cluster --name agentpay`, build images, `kind load docker-image` |
| `make kind-down` | `kind delete cluster --name agentpay` |
| `make helm-lint` | `helm dependency build` + `helm lint` with each values file |
| `make helm-template` | `helm template` × {default, kind, eks} piped to `kubeconform -strict` (D-35, D-37) |
| `make chart-push` | `helm package --version $(VERSION)` + `helm push oci://ghcr.io/bibekgupta3333/charts` (CI on tag) |
| `make k8s-secrets` | Create/update `agentpay-secrets` from `.env` (§6) |
| `make deploy-kind` | `helm upgrade --install` from the local chart dir with `values-kind.yaml`, then `helm test` |
| `make deploy-eks` | `helm upgrade --install` from `oci://…/agentpay --version $(VERSION)` with `values-eks.yaml` |
| `make eks-up` | `terraform apply` in `deploy/terraform/eks` + `aws eks update-kubeconfig` |
| `make eks-down` | `helm uninstall`, delete PVCs, `terraform destroy` |
