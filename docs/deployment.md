# AgentPay Deployment

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[testing.md](testing.md), [implementation-roadmap.md](implementation-roadmap.md) (M6).

One backend image (`agentpayd`) runs as the `api`, `gateway`, and `worker` Deployments. The
`agentpay-platform` chart supplies Postgres, Redis, and NATS. The `agentpay` chart supplies
the application, dashboard, and sandbox services. Use local Helm on kind. The EKS design
uses Argo CD to pull versioned charts and images from GHCR (D-44–D-50).

**Validation status.** Local Helm deployment and the kind fault rehearsal have run. The first
public GHCR release and automated bump PR, the OCI-backed kind Argo CD rehearsal, and the first
personal EKS deployment and teardown are pending. Anonymous pulls of both `0.6.0` OCI chart
references returned not found.

## 1. Environments

| | compose (inner loop, D-36) | kind (cluster loop, D-44) | EKS (demo, D-46) |
|---|---|---|---|
| Start | `make up` | `make kind-up k8s-secrets deploy-kind` (Helm) or `make kind-argocd` (GitOps rehearsal, §7) | `make eks-up`; Argo CD then syncs both charts (§6.1) |
| Deploys a change | `make up` rebuilds images | `make kind-up deploy-kind` rebuilds, loads, and upgrades images | merge the version-bump PR (D-37, D-50) |
| `agentpayd` | `agentpayd all` (one process) | 3 Deployments: `api`, `gateway`, `worker` | same as kind |
| Postgres 16 | container, named volume | platform chart StatefulSet, `standard` StorageClass | platform chart StatefulSet, gp3 5 GiB (external DB can be supplied, D-47) |
| Redis 7 | container | platform chart Deployment, no volume | same as kind |
| NATS JetStream | container, file store | official `nats` chart (platform dependency), 1 GiB PVC | same, gp3 1 GiB |
| `web`, `demo-merchant` | web runs separately, merchant runs in Compose | Deployments | Deployments |
| `mockfacilitator` | on (`FACILITATOR=mock`); `FACILITATOR=public` for a real Base Sepolia payment | on | on (`FACILITATOR=mock`): real testnet is **local only** (D-51) |
| Demo runner (`DEMO_MODE`, D-51) | off by default. Enable with `DEMO_MODE=true make up` | `true` | `true` (sandbox) |
| Argo CD | no | only under `make kind-argocd` | yes, installed by Terraform (D-50) |
| Images | built locally | local Helm loads images; Argo CD uses GHCR | `ghcr.io/bibekgupta3333/agentpay-*:X.Y.Z` |
| Secrets | development defaults in Compose | `make k8s-secrets` from `.env.k8s` (D-48) | SSM Parameter Store → Terraform → `agentpay-secrets` (D-48) |
| Access | `localhost` ports | `kubectl port-forward` | `kubectl port-forward` (app and Argo CD UI); optional chart Ingress needs a separately installed controller |
| Cost | 0 | 0 | ≈ USD 0.12/h while it exists (§6.5) |

Compose starts Postgres, Redis, NATS, a one-shot migration, `agentpayd all`, the merchant, and
the mock facilitator. Backend host ports are 18080 and 18081. Postgres, Redis, NATS and NATS
monitoring use 15432, 16379, 14222 and 18222. Run the dashboard separately using
[the web instructions](../apps/web/README.md) and `NEXT_PUBLIC_AGENTPAY_API_URL=http://localhost:18080`.

## 2. Kubernetes topology

```mermaid
flowchart LR
    subgraph ARGO["namespace argocd (Terraform, D-50)"]
        AC["application-controller"]
        RS["repo-server"]
        AS["server (ClusterIP)"]
        AR["redis"]
    end
    subgraph NS["namespace agentpay"]
        ING["Optional Ingress<br/>controller supplied separately"]
        subgraph PLAT["chart agentpay-platform (sync-wave 0)"]
            RD["Deployment redis :6379<br/>no volume"]
            PG[("StatefulSet postgres :5432<br/>PVC 5 GiB")]
            NATS[("nats (official chart)<br/>JetStream file store, PVC 1 GiB")]
            DUMP["CronJob pg-dump<br/>nightly"]
        end
        subgraph APPC["chart agentpay (sync-wave 1)"]
            MIG["Job migrate<br/>hook: pre-install, pre-upgrade = PreSync"]
            API["Deployment api<br/>:8080 /v1, /v1/admin"]
            GW["Deployment gateway<br/>:8081 x402"]
            WK["Deployment worker<br/>replicas 1, Recreate, :8082"]
            WEB["Deployment web :3000"]
            DM["Deployment demo-merchant :9001"]
            MF["Deployment mockfacilitator :9002<br/>on in kind + EKS (D-51)"]
        end
        SEC["Secret agentpay-secrets<br/>(Terraform from SSM, D-48)"]
    end
    EXT["Public facilitator,<br/>Base Sepolia RPC<br/>(local real-testnet runs only)"]

    AC -. "sync from GHCR charts + git values" .-> PLAT & APPC
    ING -.-> API & GW & WEB
    WEB --> API
    API --> PG & RD
    API -->|"broker → seller"| GW
    GW --> PG & DM
    GW -->|verify / settle| MF
    WK -->|mock chain RPC| MF
    GW -.-> EXT
    WK --> PG & NATS & RD
    WK -. reconciler .-> EXT
    MIG --> PG
    DUMP --> PG
    SEC -.-> API & GW & WK & MIG & PG
```

The long-running components have ClusterIP Services. Postgres also has a headless Service.
The Postgres payment-state trigger writes outbox rows for API and worker transitions. The worker
creates `AGENTPAY_EVENTS` and runs the relay and consumers. The payment path never waits on NATS.
Terraform owns the EKS infrastructure, Argo CD, the namespace and Secret, and the root Application.
Argo CD reconciles the child Applications and chart resources.

## 3. Helm charts (D-44)

Two charts, released together under one version (the git tag, D-45), deployed in order: platform first, app
second. Splitting them means the database already exists when the app chart installs, so the migrate Job is a
`pre-install,pre-upgrade` hook for Helm and an explicit **PreSync** hook for Argo CD.

### 3.1 `agentpay-platform`

```text
infra/helm/agentpay-platform/
├── Chart.yaml              # name agentpay-platform; version = appVersion = git tag (D-45); depends on nats
├── Chart.lock              # pins nats; charts/ is vendored by `helm dependency build` (gitignored)
├── values.yaml             # minimal defaults (§3.3)
├── values-kind.yaml        # StorageClass standard
├── values-eks.yaml         # StorageClass gp3, postgres.external toggle (D-47)
├── values.schema.json      # rejects missing requests/limits, unknown top-level keys
└── templates/
    ├── _helpers.tpl        # names, labels (no chart-version label on pod templates), podSecurityContext
    ├── redis/          {deployment,service}.yaml
    ├── postgres/       {statefulset,service,cronjob-pgdump}.yaml   # skipped if postgres.external.enabled
    └── smoke-job.yaml      # PostSync hook: pg_isready, redis PING, NATS /healthz?js-enabled-only=true (§8)
```

```yaml
# Chart.yaml
apiVersion: v2
name: agentpay-platform
version: 0.6.0          # overwritten by `helm package --version` in CI
appVersion: "0.6.0"
dependencies:
  - name: nats
    version: 1.2.6       # exact pin; bumped only by PR
    repository: https://nats-io.github.io/k8s/helm/charts/
```

The Postgres and NATS pod templates omit chart and version labels. A release that changes their
rendered pod specs can still roll them.

### 3.2 `agentpay`

```text
infra/helm/agentpay/
├── Chart.yaml              # name agentpay; version = appVersion = git tag (D-45); no dependencies
├── values.yaml             # minimal defaults (§3.3)
├── values-kind.yaml        # local images, pullPolicy Never, mockfacilitator on, FACILITATOR=mock, DEMO_MODE=true
├── values-eks.yaml         # GHCR images, mockfacilitator on, FACILITATOR=mock, DEMO_MODE=true (sandbox, D-51), ingress off
├── values.schema.json      # validates requests/limits and image settings, requires worker.replicas = 1
└── templates/
    ├── _helpers.tpl        # names, labels, image ref, podSecurityContext, secretKeyRef + ConfigMap
    ├── NOTES.txt           # port-forward commands, how to read the admin token
    ├── configmap.yaml      # non-secret config shared by all agentpayd modes (Postgres/Redis/NATS service names)
    ├── api/            {deployment,service}.yaml
    ├── gateway/        {deployment,service}.yaml
    ├── worker/         {deployment,service}.yaml      # probes and metrics on 8082
    ├── web/            {deployment,service}.yaml
    ├── demo-merchant/  {deployment,service}.yaml
    ├── mockfacilitator/{deployment,service}.yaml      # {{ if .Values.mockfacilitator.enabled }}
    ├── migrate/        job.yaml                       # pre-install,pre-upgrade hook (§8)
    ├── ingress.yaml                                   # {{ if .Values.ingress.enabled }}
    ├── smoke-job.yaml                                 # Helm post-install/post-upgrade and Argo CD PostSync (§8)
    └── smoke-test.yaml                                # Helm test Pod checks API and gateway readiness
```

The app chart reads `DATABASE_URL` from the Secret. Its default Redis and NATS URLs use
`agentpay-redis` and `agentpay-nats` in the same namespace.

### 3.3 values.yaml (abridged, both charts)

```yaml
# ---- agentpay (app) ----
image: { registry: ghcr.io/bibekgupta3333, tag: "", pullPolicy: IfNotPresent }   # tag defaults to appVersion
api:     { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
gateway: { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
worker:
  replicas: 1                             # schema: const 1
  resources: { requests: { cpu: 50m,  memory: 96Mi },  limits: { cpu: 250m, memory: 192Mi } }
web:             { resources: { requests: { cpu: 100m, memory: 192Mi }, limits: { cpu: 500m, memory: 384Mi } } }
demoMerchant:    { resources: { requests: { cpu: 25m,  memory: 32Mi },  limits: { cpu: 100m, memory: 64Mi } } }
mockfacilitator: { enabled: false, resources: { requests: { cpu: 25m, memory: 32Mi }, limits: { cpu: 100m, memory: 64Mi } } }   # true in values-kind/-eks
facilitator: mock                         # mock | public; public only in a local compose run (D-51)
demo: { enabled: false }                  # DEMO_MODE; true in values-kind/-eks (sandbox only, D-51)
migrate:         { resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 250m, memory: 128Mi } } }
ingress: { enabled: false, className: alb, host: "" }
secrets: { name: agentpay-secrets }       # created by Terraform (EKS) or `make k8s-secrets` (kind), only referenced

# ---- agentpay-platform ----
redis:                                    # redis:7-alpine, --save "" --appendonly no --maxmemory 64mb allkeys-lru
  resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 200m, memory: 128Mi } }
postgres:                                 # postgres:16-alpine, uid 70, probe pg_isready; password from agentpay-secrets
  external: { enabled: false }            # true ⇒ omit bundled Postgres and supply an external DATABASE_URL
  storage: { size: 5Gi, storageClassName: "" }
  resources: { requests: { cpu: 200m, memory: 384Mi }, limits: { cpu: "1", memory: 768Mi } }
  backup: { schedule: "15 0 * * *", keep: 7 }   # pg_dump to the Postgres PVC, backups/ directory on the mounted PVC
nats:                                     # official chart values (D-43)
  config:
    cluster: { enabled: false }
    jetstream: { enabled: true, fileStore: { pvc: { size: 1Gi } } }
  container: { merge: { resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 250m, memory: 256Mi } } } }
  reloader: { enabled: false }
  natsBox: { enabled: false }             # no extra pod
```

The templates set the probes, security contexts, 32 s grace period, and worker `Recreate` strategy.

### 3.4 Resource budget on one `t4g.medium` (D-46)

Requests are what the scheduler counts. System-pod requests are the EKS add-on defaults and are **approximate**;
confirm with `kubectl describe node` after `make eks-up`. EKS values (mockfacilitator on, D-51).

| Group | Pod | CPU request | Memory request | Pods |
|-------|-----|------------:|---------------:|-----:|
| System | `aws-node` (VPC CNI) | 25m | — | 1 |
| System | `kube-proxy` | 100m | — | 1 |
| System | `coredns` × 2 | 200m | 140 Mi | 2 |
| System | `ebs-csi-controller` (replicas 1, 6 containers) | ≈ 60m | ≈ 240 Mi | 1 |
| System | `ebs-csi-node` (DaemonSet, 3 containers) | ≈ 30m | ≈ 120 Mi | 1 |
| | **System subtotal** | **≈ 415m** | **≈ 500 Mi** | **6** |
| Argo CD | `application-controller` | 100m | 256 Mi | 1 |
| Argo CD | `repo-server` | 50m | 128 Mi | 1 |
| Argo CD | `server` | 25m | 64 Mi | 1 |
| Argo CD | `redis` | 25m | 32 Mi | 1 |
| | **Argo CD subtotal** | **200m** | **480 Mi** | **4** |
| Platform | `postgres` | 200m | 384 Mi | 1 |
| Platform | `redis` | 50m | 64 Mi | 1 |
| Platform | `nats` | 50m | 64 Mi | 1 |
| | **Platform subtotal** | **300m** | **512 Mi** | **3** |
| App | `api` / `gateway` | 100m + 100m | 128 + 128 Mi | 2 |
| App | `worker` | 50m | 96 Mi | 1 |
| App | `web` | 100m | 192 Mi | 1 |
| App | `demo-merchant` | 25m | 32 Mi | 1 |
| App | `mockfacilitator` (D-51) | 25m | 32 Mi | 1 |
| | **App subtotal** | **400m** | **608 Mi** | **6** |
| | **Steady state, all groups** | **≈ 1315m** | **≈ 2100 Mi (≈ 2.1 GiB)** | **19** |
| Modeled overlap | Migrate Job + one app surge pod + pg-dump | 1515m | 2420 Mi | 22 |
| Modeled rollout | All app Deployment surges + pg-dump | 1715m | 2676 Mi | 25 |
| | `t4g.medium` allocatable estimate | 1930m | 3380 Mi | 110 with prefix delegation |
| | **Minimum modeled headroom** | **215m** | **704 Mi** | **85** |

Run the local checker with Helm and PyYAML installed:

```sh
python3 .github/scripts/check-helm-budget.py
```

The checker renders the locked platform dependency, both EKS overlays, and the Argo CD chart version from
Terraform with `infra/gitops/argocd-values.yaml`. At the checked-in settings the rendered steady requests are
**900m CPU, 1600 Mi memory, and 13 pods**. The table adds the documented EKS system estimate of 415m, 500 Mi,
and six pods. Migrate and smoke run in separate sync phases. The all-surge row allows the five app Deployments
with rolling updates to each add one pod alongside the nightly backup. It excludes pods still terminating
after removal from the Deployment replica count.

Both modeled scenarios fit the documented single-node budget. After a personal EKS deploy, use
`kubectl describe node` to confirm actual allocatable resources and scheduled system requests. Check that
`kubectl get node -o jsonpath='{.items[0].status.allocatable.pods}'` returns 110. Without VPC CNI prefix
delegation the default limit of 17 pods is below the estimated steady count of 19.

The app and platform workloads run as non-root with read-only root filesystems and disable
service account token automount. The web pod gets writable `emptyDir` mounts for `/tmp`
and the Next.js cache.

**Worker lifecycle.** The worker Deployment uses one replica and `Recreate`. Claim leases,
conditional updates, and consumer deduplication coordinate work. A process-wide advisory lock
and a dedicated flush phase are unimplemented. After cancellation, unfinished claims can be
retried when their leases expire, and JetStream can redeliver unacknowledged deliveries (D-49).

**Probes and dependencies.** Backend `/readyz` checks drain state, PostgreSQL and schema
version. Redis and NATS are outside readiness. The worker serves probes and metrics on 8082.
`agentpay_outbox_pending` counts unpublished outbox rows. The Helm readiness probe allows
3 s for the backend's 2 s readiness check.

## 4. Chart and image store (D-45)

| Artifact | Reference | Version |
|----------|-----------|---------|
| `agentpayd` (api, gateway, worker, migrate) | `ghcr.io/bibekgupta3333/agentpay-agentpayd` | `X.Y.Z` |
| Dashboard / merchant / fake | `ghcr.io/bibekgupta3333/agentpay-{web,demo-merchant,mockfacilitator}` | same |
| Platform chart | `oci://ghcr.io/bibekgupta3333/charts/agentpay-platform` | `X.Y.Z` |
| App chart | `oci://ghcr.io/bibekgupta3333/charts/agentpay` | `X.Y.Z` (= `appVersion`) |

Git tag `vX.Y.Z` is the single version: images, both charts' `version` and `appVersion` all equal `X.Y.Z`. Chart
versions are immutable; a fix is a new patch tag. Nothing is installed from a floating version: Argo CD
Applications pin `targetRevision` to an exact chart version.

The [tag workflow](../.github/workflows/release.yml) builds four Linux AMD64 and ARM64 images.
It uses the backend Dockerfile's distroless `release` stage for the backend commands and the web
Dockerfile for the dashboard. Compose and local Helm use the default backend Alpine stage.
The workflow pushes both charts after the images, then verifies anonymous access to all six
artifacts before opening a bump PR. The maintainer configures public package visibility.
The first public release and Artifact Hub listing and publisher verification are pending.
CI holds no AWS or cluster credentials.

**Rollback and migrations.** Migrations are forward-only and **backward compatible (expand/contract, D-44)**: a
release never drops or renames what the previous release reads; the contract step ships in a later release. Pods
are ready when `schema_migrations` is **at or above** the version they were built for, so a rollback (git revert,
§6.2) runs older pods against the newer schema safely; it never rolls the schema back.

## 5. GitOps with Argo CD (D-50)

Terraform bootstraps Argo CD and its root Application. Argo CD pulls the platform and app
releases from Git and GHCR.

### 5.1 Release flow

```mermaid
flowchart LR
    T["new vX.Y.Z tag in owner repo"] --> CI["Release workflow validates tag"]
    CI --> IMG["buildx amd64+arm64<br/>push 4 images to GHCR"]
    IMG --> CH["helm package + push<br/>agentpay-platform, agentpay<br/>oci://ghcr.io/.../charts"]
    CH --> PR["verify anonymous pulls<br/>PR updates kind and EKS pins"]
    PR --> M["review + merge<br/>(= the deploy)"]
    M --> ROOT["Argo CD root app<br/>sees new commit"]
    ROOT --> W0["wave 0: agentpay-platform<br/>sync → Healthy"]
    W0 --> W1["wave 1: agentpay"]
    W1 --> PRE["PreSync: Job migrate"]
    PRE --> SYNC["Sync: Deployments roll,<br/>worker recreated"]
    SYNC --> POST["PostSync: smoke Job<br/>(/readyz api + gateway)"]
    W0 -.-> P0["PostSync: platform smoke Job"]
```

The bump PR updates both chart pins and the app image tag in both environments. Values-source
Git refs stay as configured. The workflow uses `GITHUB_TOKEN`. Enabling the repository’s Actions setting to allow GitHub Actions
to create and approve pull requests is still needed for the scripted bump.

### 5.2 Layout

```text
infra/gitops/
├── argocd-values.yaml          # minimal Argo CD Helm values (§5.5), used by Terraform and by make kind-argocd
├── eks/
│   ├── root.yaml               # root Application; applied once by Terraform, not synced by itself
│   └── apps/                   # what the root app syncs
│       ├── agentpay-platform.yaml   # sync-wave "0"
│       └── agentpay.yaml            # sync-wave "1"
└── kind/                       # same shape for the rehearsal (§7)
    ├── root.yaml
    └── apps/
        ├── agentpay-platform.yaml
        └── agentpay.yaml
```

### 5.3 Root Application (app-of-apps)

```yaml
# infra/gitops/eks/root.yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: root
  namespace: argocd
  finalizers: [resources-finalizer.argocd.argoproj.io]   # deleting root cascades to the child apps (§6.3)
spec:
  project: default
  source:
    repoURL: https://github.com/bibekgupta3333/agent-pay-402.git
    targetRevision: main
    path: infra/gitops/eks/apps
  destination: { server: https://kubernetes.default.svc, namespace: argocd }
  syncPolicy:
    automated: { prune: true, selfHeal: true }
    syncOptions: [ServerSideApply=true]
```

The child Applications are applied in sync-wave order. The shared health check waits for the
platform child to be Healthy and Synced at its pinned chart revision with its sync hooks finished.

### 5.4 Child Applications (multi-source)

```yaml
# infra/gitops/eks/apps/agentpay.yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: agentpay
  namespace: argocd
  annotations:
    argocd.argoproj.io/sync-wave: "1"              # after agentpay-platform (wave 0)
  finalizers: [resources-finalizer.argocd.argoproj.io]
spec:
  project: default
  sources:
    - repoURL: ghcr.io/bibekgupta3333/charts        # Helm OCI repo (no oci:// prefix; declared as OCI in §5.6)
      chart: agentpay
      targetRevision: "0.6.0"                      # exact chart version
      helm:
        releaseName: agentpay
        valueFiles:
          - $values/infra/helm/agentpay/values-eks.yaml
        valuesObject:
          image:
            registry: ghcr.io/bibekgupta3333
            tag: "0.6.0"
    - repoURL: https://github.com/bibekgupta3333/agent-pay-402.git
      targetRevision: main
      ref: values                                  # exposes this repo as $values; renders nothing itself
  destination: { server: https://kubernetes.default.svc, namespace: agentpay }
  syncPolicy:
    automated: { prune: true, selfHeal: true }
    syncOptions: [ServerSideApply=true]            # namespace and Secret already exist (Terraform)
    retry: { limit: 3, backoff: { duration: 10s, factor: 2, maxDuration: 2m } }
```

`infra/gitops/eks/apps/agentpay-platform.yaml` is the same with `name: agentpay-platform`, `sync-wave: "0"`,
`chart: agentpay-platform`, `releaseName: agentpay-platform`, `$values/infra/helm/agentpay-platform/values-eks.yaml`,
and `PruneLast=true` in `syncOptions`. The Postgres and NATS StatefulSet claim templates carry
`argocd.argoproj.io/sync-options: Prune=false`. Teardown explicitly checks for claims left behind
and their backing volumes (§6.3).

Values come from `main`, the chart from a pinned version. A values-only change therefore deploys on merge as well;
a values key the pinned chart doesn't know is rejected by `values.schema.json`, so the sync fails instead of
silently ignoring it.

### 5.5 Minimal Argo CD values

[Shared values](../infra/gitops/argocd-values.yaml) are used with chart `10.20.0` by both bootstraps.
They size one controller, repo server, API server and Redis, disable Dex and notifications, and set
ApplicationSet replicas to zero. The server uses a ClusterIP Service and `server.insecure: true`.
Access it over a local HTTP port-forward. The child health check considers sync status, pinned
chart revision and hook status before unblocking wave 1.

### 5.6 How Argo CD authenticates

The GHCR packages must be **public** for this configuration to pull anonymously (D-45):

| Source | Credentials |
|--------|-------------|
| GHCR OCI charts | **None.** Argo CD still has to be told the repo is OCI (`enableOCI`), which the non-secret `configs.repositories` entry in the shared values does. |
| Git repo (values, gitops) | None while the GitHub repo is public (plain HTTPS clone). |
| Images | None: nodes pull anonymously. |

## 6. EKS via Terraform (D-46)

The [Terraform source](../infra/terraform/README.md) has two roots. `bootstrap` owns the private,
versioned SSE-KMS state bucket, the KMS key and the budget. These stay after cluster teardown.
The budget defaults to USD 30/month with alerts at 50% actual and 100% forecast. The `eks` root
uses native S3 locking and stores decrypted SSM values in protected state. Noncurrent state
versions expire after 30 days.

The [EKS root](../infra/terraform/eks/) defaults to `us-east-1`, cluster `agentpay`, and Kubernetes
`1.35` with standard support. Supply two availability zones and the operator's IPv4 CIDRs.
`network.tf` creates two public subnets and an internet gateway. Nodes use the private Kubernetes
API endpoint. The public endpoint is CIDR-restricted. One ARM64 `t4g.medium` Spot node group uses
the first subnet with min/desired/max of 1/1/2. VPC CNI prefix delegation and the kubelet pod cap of
110 are configured together. VPC CNI and EBS CSI use separate IRSA roles.

Terraform creates an encrypted default `gp3` StorageClass with `WaitForFirstConsumer` and `Delete`.
Set `demote_legacy_gp2` if the cluster has a legacy default gp2 class. `argocd.tf` installs Argo CD
and applies the root with `kubectl_manifest`, which discovers the CRD at apply time. The EKS root
provisions no load balancer controller, RDS instance or SSM credentials. To enable the chart's
Ingress, supply a controller and set `ingress.host`.

### 6.1 Bootstrap order

```mermaid
flowchart LR
    B["once: terraform apply<br/>bootstrap/ (state bucket,<br/>budget alarm)"] --> S["once: put SSM<br/>SecureStrings (§8)"]
    S --> TF["make eks-up:<br/>terraform apply eks/<br/>VPC, EKS, node, add-ons"]
    TF --> SECR["namespace agentpay +<br/>agentpay-secrets"]
    TF --> ARGO["helm_release argo-cd"]
    SECR & ARGO --> ROOT["kubectl_manifest root"]
    ROOT --> P["wave 0: agentpay-platform<br/>Healthy"]
    P --> A["wave 1: agentpay<br/>PreSync migrate → pods → PostSync smoke"]
```

**Pending live acceptance.** Publish the pinned OCI artifacts before testing sync. Prepare the personal `agentpay` profile and fill in the Terraform
variable examples for both roots. Copy `infra/terraform/eks/eks.backend.hcl.example` to
`infra/terraform/eks/eks.backend.hcl` with the actual state bucket, region and allowed personal
account. Create the four SSM parameters (§8) before applying the EKS root.

```bash
terraform -chdir=infra/terraform/bootstrap init
terraform -chdir=infra/terraform/bootstrap apply
AGENTPAY_AWS_ACCOUNT_ID=123456789012 make eks-up
```

Replace the sample account ID. `make eks-up` checks the personal profile's STS account, initializes
the backend with `eks.backend.hcl`, applies the EKS root, and updates kubeconfig. Confirm that
context before retrieving the initial password with `argocd admin initial-password -n argocd`.
Forward Argo CD over HTTP, then rotate the password and remove the initial Secret after the new
login works. Use separate terminals for the forwards:

```bash
kubectl -n argocd port-forward svc/argocd-server 18080:80
kubectl -n agentpay port-forward svc/agentpay-api 8080:8080
kubectl -n agentpay port-forward svc/agentpay-web 3000:3000
```

### 6.2 Day-2 operations

| Task | How |
|------|-----|
| **Release** | Tag `vX.Y.Z`, verify the public packages, then review and merge the bump PR. Argo CD reconciles the new pins from Git. |
| **Rollback** | `git revert` the bump commit and merge. Argo CD syncs the previous chart version; migrations are additive, so older pods run on the newer schema (§4). The Argo CD UI "Rollback" button is unavailable while auto-sync is on, by design. |
| **Values change** | PR to `infra/helm/<chart>/values-eks.yaml`; merge = deploy. |
| **Drift** | Argo CD self-heals edits or scaling of managed objects. Manual changes go through git. |
| **Pause syncing** (debugging) | Disabling auto-sync on a child app is itself drift: the root app self-heals it back. Commit the change to `infra/gitops/eks/apps/*.yaml`, or pause the root first: `argocd app set root --sync-policy none`, then the child. Re-enable afterwards. |
| **Inspect / force sync** | Use the Argo CD port-forward above, then `argocd login localhost:18080 --plaintext --username admin`, `argocd app get agentpay`, `argocd app diff agentpay`, `argocd app sync agentpay`. |
| **Failed migrate** | The PreSync Job fails, the sync stops before any pod is replaced, the old pods keep serving. Fix forward with a new tag. `kubectl -n agentpay logs job/agentpay-migrate`. |
| **Testnet payment check** | **Local only (D-51):** EKS stays on the mock facilitator. Run `FACILITATOR=public make up` + `make testnet-smoke` on the laptop and record the tx hash. |
| **Secret rotation** | Update SSM, `terraform apply`, `kubectl -n agentpay rollout restart deploy` (rollouts are not drift: Argo CD ignores the restart annotation change). |

### 6.3 Manual teardown (D-50, WBS 6.5.5)

**Pending live rehearsal.** `make eks-down` and `make db-dump` are unimplemented. Confirm the
personal account and exact Kubernetes context first. Export a manual Postgres dump if needed.

Order matters: objects created from inside the cluster (ALB, EBS volumes) are not in Terraform state and would
block VPC deletion or keep billing if the cluster disappears first. So the root Application goes first, and
`terraform destroy` runs on `eks` only once nothing in-cluster still owns an AWS resource.

```bash
kubectl -n argocd delete application root --cascade=foreground --wait   # finalizers: child apps → Ingress (ALB) → workloads
kubectl -n argocd get applications
kubectl -n agentpay delete pvc --all --wait               # claims left behind (StatefulSet claims, Prune=false); reclaim Delete removes the EBS volumes
kubectl get pv                                         # confirm the sandbox PVs are gone
# Confirm EBS cleanup before continuing.
terraform -chdir=infra/terraform/eks destroy
```

Record the sandbox PV volume handles before deleting claims. Confirm their EBS volumes are gone,
including any retained volumes, before destroying the EKS root. If a load balancer was provisioned
separately, confirm its resources are gone as well. Use the personal `agentpay` profile for those
checks. The state bucket, budget and externally managed SSM parameters stay.

### 6.4 Destroy after the demo

The control plane bills by the hour whether or not anything runs. Bring the cluster up for a demo or the M7 run,
capture evidence (`make audit`, `make demo` output, screenshots; the testnet tx hash comes from the local run), then follow the manual teardown in §6.3 the same day.

### 6.5 Cost (estimate)

Planning estimate for `us-east-1`. Actual prices and Spot capacity can vary.

| Item | ≈ USD / hour | ≈ USD / 30 days if left on |
|------|-------------:|---------------------------:|
| EKS control plane (standard support) | 0.10 | 73 |
| 1 × `t4g.medium` Spot (on-demand ≈ 0.034) | 0.01–0.015 | 8–11 |
| Node public IPv4 address | 0.005 | 3.6 |
| gp3: 20 GiB node root + 5 GiB Postgres + 1 GiB NATS | ≈ 0.003 | ≈ 2 |
| Argo CD | 0 (runs on the same node; §3.4 shows no second node is needed) | 0 |
| SSM Parameter Store (standard SecureString, `aws/ssm` key) | 0 | 0 |
| NAT gateway / ALB / CloudWatch control-plane logs | 0 (not created by default) | 0 |
| **Total while the cluster exists** | **≈ 0.12** | **≈ 87–90** |
| Outside the cluster estimate | S3 state storage, customer-managed KMS key and AWS Budgets | Billed independently |
| ALB (requires a separately installed controller) | + ≈ 0.025 + LCU | + ≈ 18 |
| If a second Spot node is ever running (Spot replacement overlap) | + ≈ 0.015 | — |

A 4-hour demo costs roughly USD 0.50. Leaving the cluster up for a month costs ~USD 90; the USD 30 budget
alarm emails you long before that.

## 7. kind rehearsal (`make kind-argocd`)

Run `make kind-argocd` from a branch available in GitHub. The target uses an isolated kubeconfig
for the dedicated `agentpay-argocd` kind cluster, installs the pinned Argo CD chart, applies the
sandbox Secret, and applies the root Application. Set `BRANCH` or `REVISION` to override the root's
Git branch. The child values refs still follow `main` unless changed in their manifests.

Both environments use pinned public OCI charts. The kind Application overrides the local image
settings with the GHCR registry, image tag and `IfNotPresent`. The OCI-backed rehearsal is pending
the public release. Use `make kind-up k8s-secrets deploy-kind` to test unreleased charts locally.

## 8. Secrets, migrations and upgrades

**Secrets on EKS (D-48).** Create the SSM SecureStrings out of band under `/agentpay/eks/` using
the personal `agentpay` profile. The keys are `POSTGRES_PASSWORD`, `DATABASE_URL`,
`AGENTPAY_ADMIN_TOKEN` and `AGENTPAY_MASTER_KEY`. The EKS root checks the parameter type and creates
`agentpay-secrets`. For kind, copy [the example](../infra/kind/env.example) to the git-ignored
`.env.k8s`, fill in the values, and run `make k8s-secrets`. Override `KIND_CLUSTER`, `K8S_NAMESPACE`,
or `K8S_ENV_FILE` for a named local Helm rehearsal.

The charts reference keys through `secretKeyRef` and never render secret values; `values*.yaml` and
`infra/gitops/` contain no secrets. `POSTGRES_PASSWORD` is the in-cluster Postgres superuser password (the same
one embedded in `DATABASE_URL`).

**Migrations.** `templates/migrate/job.yaml` in the app chart runs `agentpayd migrate` with
`helm.sh/hook: pre-install,pre-upgrade` (D-44), `hook-weight: "-5"`,
`hook-delete-policy: before-hook-creation,hook-succeeded`, `backoffLimit: 2`. Separate Argo CD annotations declare the **PreSync**
hook, wave `-5` and delete policy, and runs it on every sync of `agentpay`, including the first. Because
the platform chart (wave 0) is Healthy before the app chart syncs, Postgres is always there. A failed migration
stops the sync before any pod is replaced. Pods also refuse traffic until migrations are applied (`/readyz`), so a
skipped hook cannot serve a stale schema. With plain Helm on kind the same annotations behave identically
(install the platform chart first). Migrate hook acceptance: WBS 6.1.6.

**Smoke test (D-50).** Both charts have Helm post-install/post-upgrade Jobs with explicit Argo CD
PostSync annotations. The platform Job checks Postgres readiness, Redis and JetStream. The app
Job checks `/readyz` on API and gateway, and makes a mock purchase when both `demo.enabled` and
`mockfacilitator.enabled` are true. Local `make deploy-kind` also runs the separate `helm test`
readiness Pod, which Argo CD skips.

**Upgrade order** (one sync of the root app): wave 0 `agentpay-platform` (apply changes and run PostSync platform smoke) → wave 1 `agentpay`: PreSync `migrate` → `api`, `gateway`, `web`,
`demo-merchant` roll (`maxUnavailable: 0`, `maxSurge: 1`) → `worker` recreated (a few seconds without
relay/consumers; the outbox absorbs it) → PostSync smoke. Postgres and Redis images change only on a deliberate
values change; a Postgres major upgrade is dump/restore, never an in-place sync.

**Python agent against the cluster.** The broker reaches the gateway by cluster DNS (`http://agentpay-gateway:8081`),
so the agent only needs the API:

```bash
kubectl -n agentpay port-forward svc/agentpay-api 8080:8080 &
AGENTPAY_BASE_URL=http://localhost:8080 AGENTPAY_API_KEY=apk_test_... make agent-demo TICKER=NVDA
kubectl -n agentpay port-forward svc/agentpay-gateway 8081:8081   # only for direct x402 clients
```

## 9. Observability on Kubernetes (D-34)

| Signal | kind | EKS |
|--------|------|-----|
| Logs (`slog` JSON) | `kubectl logs -l app.kubernetes.io/part-of=agentpay` | same; no log shipping |
| Metrics `/metrics` | `kubectl port-forward` + `curl` | same |
| Deploy state | Argo CD UI (under `kind-argocd`) | Argo CD UI over a local port-forward: sync status, health, last synced revision |

No monitoring pods run in the cluster: that keeps the node at one `t4g.medium`. Grafana, Tempo and OpenTelemetry
tracing are post-1.0 (D-34).

### 9.1 Sandbox recovery commands

`agentpayd relay --republish-since 2026-11-29T00:00:00Z` rebuilds a lost event stream from retained,
published outbox rows. Set `DATABASE_URL` and `NATS_URL` for the sandbox. Choose the UTC cutoff for the
affected interval. Replay preserves event IDs and consumer deduplication records.

`agentpayd report 2026-11-29` compares a completed UTC day of buyer payments with confirmed USDC transfers.
Set `DATABASE_URL` and `CHAIN_RPC_URL` for the same sandbox. Omitting the date uses the previous UTC day.
The report prints exact unit totals and records any mismatches in PostgreSQL. The [public report evidence](evidence/base-sepolia-daily-report.json) uses confirmed Base Sepolia blocks and a fresh ledger containing zero agents and payments. [Base Sepolia RPC details](https://docs.base.org/get-started/connect-to-base)

## 10. Make targets

| Implemented target | Does |
|--------------------|------|
| `make kind-up` | Create local cluster and namespace, build four images, and load them into kind |
| `make k8s-secrets` | Create or update `agentpay-secrets` from `.env.k8s` on kind |
| `make deploy-kind` | Upgrade or install platform then app with local images, wait for the smoke hooks, and run `helm test agentpay` |
| `make kind-argocd` | Install local Argo CD, apply the Secret and root Application (§7) |
| `make release-verify` | Lint the tag workflow and test the GitOps version-bump script locally |
| `make eks-up` | Validate the personal account, initialize the backend, apply the EKS root and update kubeconfig (§6.1) |

**Unimplemented Make targets:** `kind-down`, `argocd-ui`, `argocd-password`, `helm-lint`,
`helm-template`, `chart-push`, `deploy-eks`, `db-dump` and `eks-down`. Use
`kind delete cluster --name agentpay` for the default local Helm cluster, direct Argo CD commands
in §6.1, and the manual teardown in §6.3. Helm and schema checks run in
[PR CI](../.github/workflows/pr.yml). The tag workflow handles publishing and proposes the GitOps
pin changes.
