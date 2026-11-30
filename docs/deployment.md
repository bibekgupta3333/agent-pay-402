# AgentPay Deployment

Builds on [design-decisions.md](design-decisions.md) (`D-xx`). Related: [architecture.md](architecture.md),
[testing.md](testing.md), [implementation-roadmap.md](implementation-roadmap.md) (M6).

One image (`agentpayd`, D-01) runs as three Deployments (`api`, `gateway`, `worker`). Everything ships as **two Helm
charts** (D-44): `agentpay-platform` (Postgres, Redis, NATS: installed first, changes rarely) and `agentpay` (the
app: releases often). Both are stored with the images in **GHCR** (D-45). On kind they can be installed with plain
Helm; on the **one-node Spot EKS cluster in a real AWS account** (D-46) they are deployed only by **Argo CD**
(D-50): a release is a merged pull request, never a `helm install` from a laptop or from CI. The cluster exists only
while a demo runs. Money correctness lives only in Postgres (D-12); Redis and NATS can disappear without losing a
cent (D-42, D-43).

## 1. Environments

| | compose (inner loop, D-36) | kind (cluster loop, D-44) | EKS (demo, D-46) |
|---|---|---|---|
| Start | `make up` | `make kind-up deploy-kind` (Helm) or `make kind-argocd` (GitOps rehearsal, §7) | `make eks-up`; Argo CD then syncs both charts (§6.1) |
| Deploys a change | restart container | `make deploy-kind` | merge the version-bump PR (D-37, D-50) |
| `agentpayd` | `agentpayd all` (one process) | 3 Deployments: `api`, `gateway`, `worker` | same as kind |
| Postgres 16 | container, named volume | platform chart StatefulSet, `standard` StorageClass | platform chart StatefulSet, gp3 5 GiB (or RDS, D-47) |
| Redis 7 | container | platform chart Deployment, no volume | same as kind |
| NATS JetStream | container, file store | official `nats` chart (platform dependency), 1 GiB PVC | same, gp3 1 GiB |
| `web`, `demo-merchant` | containers | Deployments | Deployments |
| `mockfacilitator` | on (`FACILITATOR=mock`); `FACILITATOR=public` for a real Base Sepolia payment | on | on (`FACILITATOR=mock`): real testnet is **local only** (D-51) |
| Demo runner (`DEMO_MODE`, D-51) | `true` | `true` | `true` (sandbox) |
| Argo CD | no | only under `make kind-argocd` | yes, installed by Terraform (D-50) |
| Images | built locally | built locally, `kind load` | `ghcr.io/bibekgupta3333/agentpay-*:X.Y.Z` |
| Secrets | `.env` | `make k8s-secrets` from `.env` (D-48) | SSM Parameter Store → Terraform → `agentpay-secrets` (D-48) |
| Access | `localhost` ports | `kubectl port-forward` | `kubectl port-forward` (app and Argo CD UI); optional ALB (`ingress.enabled`) |
| Cost | 0 | 0 | ≈ USD 0.12/h while it exists (§6.5) |

**Compose as built in M0** (`infra/compose/docker-compose.yml`): only `postgres:16`, `redis:7` and
`nats:2.15.3-alpine` (`-js -sd /data -m 8222`), on host ports 15432, 16379, 14222 and 18222 (NATS monitoring), with
healthchecks so `make up` waits until all three are healthy. `agentpayd`, `demo-merchant` and `mockfacilitator` join
in M1 and `web` in M5. Local env vars are documented in `infra/compose/.env.example` (copy to a git-ignored `.env`).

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
        ING["Ingress (ALB)<br/>optional"]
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
            WK["Deployment worker<br/>replicas 1 + advisory lock"]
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
    GW -.-> EXT
    WK --> PG & NATS & RD
    WK -. reconciler .-> EXT
    MIG --> PG
    DUMP --> PG
    SEC -.-> API & GW & WK & MIG & PG
```

Every box has a `ClusterIP` Service named `agentpay-<component>` (Postgres also gets a headless one for the
StatefulSet). Only `api` writes the outbox; only `worker` talks to NATS (relay, consumers, D-25, D-43) and owns
the JetStream stream (`AGENTPAY_EVENTS`, created idempotently on start). The payment path never waits on NATS.
Argo CD owns everything in `agentpay` except the Secret; Terraform owns Argo CD itself, the namespace and the
Secret (D-50).

## 3. Helm charts (D-44)

Two charts, released together under one version (the git tag, D-45), deployed in order: platform first, app
second. Splitting them means the database already exists when the app chart installs, so the migrate Job is a
plain `pre-install,pre-upgrade` hook (Argo CD runs it as **PreSync**), and a routine app release never touches the
stateful pods.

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
    ├── postgres/       {statefulset,service,service-headless,cronjob-pgdump}.yaml   # skipped if postgres.external.enabled
    └── smoke-job.yaml      # PostSync hook: pg_isready, redis PING, NATS /healthz?js-enabled-only=true (§8)
```

```yaml
# Chart.yaml
apiVersion: v2
name: agentpay-platform
version: 0.1.0          # overwritten by `helm package --version` in CI
appVersion: "0.1.0"
dependencies:
  - name: nats
    version: 1.2.6       # exact pin; bumped only by PR
    repository: https://nats-io.github.io/k8s/helm/charts/
```

Pod templates carry no `helm.sh/chart` or version label, so a version-only bump of this chart renders identical
pods and never restarts Postgres or NATS.

### 3.2 `agentpay`

```text
infra/helm/agentpay/
├── Chart.yaml              # name agentpay; version = appVersion = git tag (D-45); no dependencies
├── values.yaml             # minimal defaults (§3.3)
├── values-kind.yaml        # local images, pullPolicy Never, mockfacilitator on, FACILITATOR=mock, DEMO_MODE=true
├── values-eks.yaml         # GHCR images, mockfacilitator on, FACILITATOR=mock, DEMO_MODE=true (sandbox, D-51), ingress off
├── values.schema.json      # rejects missing requests/limits, empty image tags, worker.replicas != 1, unknown keys
└── templates/
    ├── _helpers.tpl        # names, labels, image ref, podSecurityContext, envFrom secret + configmap
    ├── NOTES.txt           # port-forward commands, how to read the admin token
    ├── configmap.yaml      # non-secret config shared by all agentpayd modes (Postgres/Redis/NATS service names)
    ├── api/            {deployment,service}.yaml
    ├── gateway/        {deployment,service}.yaml
    ├── worker/         {deployment,service}.yaml      # service = metrics only
    ├── web/            {deployment,service}.yaml
    ├── demo-merchant/  {deployment,service}.yaml
    ├── mockfacilitator/{deployment,service}.yaml      # {{ if .Values.mockfacilitator.enabled }}
    ├── migrate/        job.yaml                       # pre-install,pre-upgrade hook (§8)
    ├── ingress.yaml                                   # {{ if .Values.ingress.enabled }}
    └── smoke-job.yaml                                 # PostSync hook: /readyz api + gateway; on kind + one mock purchase (§8)
```

The app chart finds the platform by fixed Service names (`agentpay-postgres`, `agentpay-redis`, `agentpay-nats`)
in the same namespace; there is no chart dependency between the two.

### 3.3 values.yaml (abridged, both charts)

```yaml
# ---- agentpay (app) ----
image: { registry: ghcr.io/bibekgupta3333, tag: "", pullPolicy: IfNotPresent }   # tag defaults to appVersion
podSecurityContext: { runAsNonRoot: true, runAsUser: 65532, fsGroup: 65532, seccompProfile: { type: RuntimeDefault } }
securityContext: { allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: { drop: [ALL] } }
probes:                                   # agentpayd modes; web/demo-merchant use GET /
  liveness:  { httpGet: { path: /livez },  periodSeconds: 10, failureThreshold: 3 }
  readiness: { httpGet: { path: /readyz }, periodSeconds: 5,  timeoutSeconds: 3, failureThreshold: 2 }   # > 2 s server check
terminationGracePeriodSeconds: 32         # D-49

api:     { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
gateway: { replicas: 1, resources: { requests: { cpu: 100m, memory: 128Mi }, limits: { cpu: 500m, memory: 256Mi } } }
worker:
  replicas: 1                             # schema: const 1
  strategy: Recreate                      # old pod is gone before the new one starts
  resources: { requests: { cpu: 50m,  memory: 96Mi },  limits: { cpu: 250m, memory: 192Mi } }
web:             { resources: { requests: { cpu: 100m, memory: 192Mi }, limits: { cpu: 500m, memory: 384Mi } } }
demoMerchant:    { resources: { requests: { cpu: 25m,  memory: 32Mi },  limits: { cpu: 100m, memory: 64Mi } } }
mockfacilitator: { enabled: false, resources: { requests: { cpu: 25m, memory: 32Mi }, limits: { cpu: 100m, memory: 64Mi } } }   # true in values-kind/-eks
facilitator: mock                         # mock | public; public only in a local compose run (D-51)
demo: { enabled: false }                  # DEMO_MODE; true in values-kind/-eks (sandbox only, D-51)
migrate:         { resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 250m, memory: 128Mi } } }
ingress: { enabled: false, className: alb }
secrets: { name: agentpay-secrets }       # created by Terraform (EKS) or `make k8s-secrets` (kind), only referenced

# ---- agentpay-platform ----
redis:                                    # redis:7-alpine, --save "" --appendonly no --maxmemory 64mb allkeys-lru
  resources: { requests: { cpu: 50m, memory: 64Mi }, limits: { cpu: 200m, memory: 128Mi } }
postgres:                                 # postgres:16-alpine, uid 70, probe pg_isready; password from agentpay-secrets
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
```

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
| Transient | `migrate` Job (PreSync) + one rolling-update surge pod (`web`, the largest) | + 150m | + 256 Mi | + 2 |
| Transient | `pg-dump` CronJob (nightly, not during a release) | + 50m | + 64 Mi | + 1 |
| | **Peak (release + surge + nightly dump overlapping)** | **≈ 1515m** | **≈ 2420 Mi (≈ 2.4 GiB)** | **22** |
| | `t4g.medium` allocatable | ≈ 1930m | ≈ 3.3 GiB (≈ 3380 Mi) | 110 with prefix delegation |
| | **Headroom at peak** | **≈ 415m (78 % used)** | **≈ 960 Mi (72 % used)** | |

**Verdict: everything fits on one node.** Argo CD adds 200m / 480 Mi; our own pods (platform + app) request
700m / 1120 Mi, so app + platform + Argo CD = 900m / 1600 Mi, against ≈ 1515m / ≈ 2.8 GiB left after system pods.
The node group stays **desired 1**; `max 2` is only for Spot replacement and the occasional surge, not a steady
second node. Limits are
overcommitted (normal for a sandbox); a pod that bursts past its memory limit is OOM-killed and restarted, it does
not starve Postgres, which has the largest request.

**Pod count.** Steady state is 19 pods and peak 22. The default VPC CNI limit for a
`t4g.medium` is **17 pods**, so without prefix delegation the cluster would not even reach steady state. Prefix
delegation (set on the `vpc-cni` add-on before the node group is created, §6) raises the limit to 110 at no cost;
it is required, not optional. Check after `make eks-up`:
`kubectl get node -o jsonpath='{.items[0].status.allocatable.pods}'` must print `110`.

Security: every pod runs non-root with a read-only root filesystem (`web` gets an `emptyDir` on `/tmp` and
`.next/cache`; Postgres and Redis use their image's own non-root uid). No AgentPay pod mounts the service-account
token (`automountServiceAccountToken: false`); only Argo CD's own pods and the EBS CSI controller (IRSA) do.

**Worker is a singleton.** `replicas: 1` + `strategy: Recreate` keeps one pod. As a second guard the worker takes
`pg_try_advisory_lock(hashtext('agentpay-worker'))` on a dedicated connection at start; without the lock it
idles and `/readyz` reports `standby` (planned). The lock dies with the connection, so a killed pod frees it at once. The
relay and NATS consumers are safe with two instances anyway (`SKIP LOCKED`, dedupe on `event_id`); the lock
protects the reconciler and restart sweep, which assume one owner (D-17, D-18, D-49).

**Probes and dependencies.** `/readyz` checks Postgres and applied migrations only. Redis is not in readiness
(it fails open, D-42); NATS outage only grows the outbox (D-35), so the worker stays ready and exports
`agentpay_outbox_lag_seconds`. The readiness probe's `timeoutSeconds: 3` sits above the 2 s server-side check
(`httpapi.ReadyCheckTimeout`), so a slow database yields a 503 rather than a kubelet timeout; the default of 1 s would
cut the check short.

## 4. Chart and image store (D-45)

| Artifact | Reference | Version |
|----------|-----------|---------|
| `agentpayd` (api, gateway, worker, migrate) | `ghcr.io/bibekgupta3333/agentpay-agentpayd` | `X.Y.Z` + `sha-<short>` |
| Dashboard / merchant / fake | `ghcr.io/bibekgupta3333/agentpay-{web,demo-merchant,mockfacilitator}` | same |
| Platform chart | `oci://ghcr.io/bibekgupta3333/charts/agentpay-platform` | `X.Y.Z` |
| App chart | `oci://ghcr.io/bibekgupta3333/charts/agentpay` | `X.Y.Z` (= `appVersion`) |

Git tag `vX.Y.Z` is the single version: images, both charts' `version` and `appVersion` all equal `X.Y.Z`. Chart
versions are immutable; a fix is a new patch tag. Nothing is installed from a floating version: Argo CD
Applications pin `targetRevision` to an exact chart version.

```bash
# images (multi-arch so arm64 Graviton nodes and amd64 laptops both work, D-46)
docker buildx build --platform linux/amd64,linux/arm64 \
  -t ghcr.io/bibekgupta3333/agentpay-agentpayd:0.1.0 --push --build-arg CMD=agentpayd -f apps/backend/Dockerfile apps/backend

# charts (CI on tag; GITHUB_TOKEN with packages: write)
helm dependency build infra/helm/agentpay-platform
for c in agentpay-platform agentpay; do
  helm package infra/helm/$c --version 0.1.0 --app-version 0.1.0 -d dist/
  helm push dist/$c-0.1.0.tgz oci://ghcr.io/bibekgupta3333/charts
done
```

The charts are pushed **after** the images, so a published chart never points at a missing tag. The GHCR
packages are set to public once by hand. **ECR alternative:** the same commands with
`<acct>.dkr.ecr.<region>.amazonaws.com`, if the registry must be private; nodes then need
`AmazonEC2ContainerRegistryReadOnly` and Argo CD needs a repository Secret (§5.6). CI never runs `helm install`
and holds no AWS or cluster credentials (D-37, D-46).

**Rollback and migrations.** Migrations are forward-only and **backward compatible (expand/contract, D-44)**: a
release never drops or renames what the previous release reads; the contract step ships in a later release. Pods
are ready when `schema_migrations` is **at or above** the version they were built for, so a rollback (git revert,
§6.2) runs older pods against the newer schema safely; it never rolls the schema back.

## 5. GitOps with Argo CD (D-50)

Argo CD owns everything inside the cluster except itself and the Secret. Terraform installs a minimal Argo CD and
one root Application; from then on the cluster pulls its desired state from git and GHCR. Nothing pushes into the
cluster.

### 5.1 Release flow

```mermaid
flowchart LR
    T["git tag v0.2.0"] --> CI["CI: lint, test, helm lint,<br/>kubeconform charts + gitops (D-37)"]
    CI --> IMG["buildx amd64+arm64<br/>push 4 images to GHCR"]
    IMG --> CH["helm package + push<br/>agentpay-platform, agentpay<br/>oci://ghcr.io/.../charts"]
    CH --> PR["CI opens PR:<br/>targetRevision 0.1.0 → 0.2.0<br/>in infra/gitops/eks/apps/"]
    PR --> M["review + merge<br/>(= the deploy)"]
    M --> ROOT["Argo CD root app<br/>sees new commit"]
    ROOT --> W0["wave 0: agentpay-platform<br/>sync → Healthy"]
    W0 --> W1["wave 1: agentpay"]
    W1 --> PRE["PreSync: Job migrate"]
    PRE --> SYNC["Sync: Deployments roll,<br/>worker recreated"]
    SYNC --> POST["PostSync: smoke Job<br/>(/readyz api + gateway)"]
    W0 -.-> P0["PostSync: platform smoke Job"]
```

The bump PR changes `agentpay`'s `targetRevision` on every tag. It changes `agentpay-platform`'s only when
`infra/helm/agentpay-platform/` changed since the previous tag, so a routine release leaves the stateful wave
untouched (and §3.1 makes even a version-only bump a no-op for its pods). If the PR is opened with the default
`GITHUB_TOKEN`, GitHub does not trigger `pull_request` workflows on it; CI opens it with a GitHub App token (or
the checks are re-run by hand) so `kubeconform` runs on the bump before merge.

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

The child Applications are applied in sync-wave order. Argo CD only waits for wave 0 to be **Healthy** before
wave 1 if it can assess an `Application`'s health, which it does not by default since v1.8; the health check in
§5.5 (`resource.customizations.health.argoproj.io_Application`) restores that, so the app's PreSync migrate never
runs before Postgres is ready.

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
      targetRevision: 0.1.0                        # exact chart version; changed only by the bump PR (D-37)
      helm:
        releaseName: agentpay
        valueFiles:
          - $values/infra/helm/agentpay/values-eks.yaml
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
and `PruneLast=true` added to `syncOptions`. Its PVC-producing objects carry
`argocd.argoproj.io/sync-options: Prune=false` (D-50), so a mistaken prune can never delete Postgres or NATS
data; the PVCs created from StatefulSet `volumeClaimTemplates` are not tracked by Argo CD at all and are only
removed by the explicit teardown step (§6.3).

Values come from `main`, the chart from a pinned version. A values-only change therefore deploys on merge as well;
a values key the pinned chart doesn't know is rejected by `values.schema.json`, so the sync fails instead of
silently ignoring it.

### 5.5 Minimal Argo CD values

```yaml
# infra/gitops/argocd-values.yaml   (chart argo-cd, version pinned in Terraform)
dex:           { enabled: false }               # no SSO (D-07); local admin only
notifications: { enabled: false }
applicationSet: { replicas: 0 }                 # the chart has no on/off switch; 0 replicas = no pod (D-07)
redis:         { enabled: true }                # Argo's own cache; not HA (D-07)
redis-ha:      { enabled: false }
controller:
  replicas: 1
  resources: { requests: { cpu: 100m, memory: 256Mi }, limits: { cpu: 500m, memory: 512Mi } }
repoServer:
  replicas: 1
  resources: { requests: { cpu: 50m, memory: 128Mi }, limits: { cpu: 500m, memory: 512Mi } }
server:
  replicas: 1
  service: { type: ClusterIP }                  # port-forward only (D-46)
  resources: { requests: { cpu: 25m, memory: 64Mi }, limits: { cpu: 200m, memory: 256Mi } }
redis:
  resources: { requests: { cpu: 25m, memory: 32Mi }, limits: { cpu: 100m, memory: 64Mi } }
configs:
  params:
    server.insecure: true                       # TLS terminates at kubectl port-forward; no Ingress for Argo
  cm:
    admin.enabled: true
    timeout.reconciliation: 180s
    resource.customizations.health.argoproj.io_Application: |   # lets sync waves wait on child app health (§5.3)
      hs = {}
      hs.status = "Progressing"
      hs.message = ""
      if obj.status ~= nil and obj.status.health ~= nil then
        hs.status = obj.status.health.status
        if obj.status.health.message ~= nil then hs.message = obj.status.health.message end
      end
      return hs
  repositories:
    ghcr-charts:                                # declares the OCI Helm repo; no credentials (public)
      url: ghcr.io/bibekgupta3333/charts
      name: ghcr-charts
      type: helm
      enableOCI: "true"
```

(`redis:` is shown twice only to separate the switch from the sizing; in the real file it is one key.)

### 5.6 How Argo CD authenticates

The GHCR packages are **public** (D-45), so neither Argo CD nor the nodes need pull credentials:

| Source | Credentials |
|--------|-------------|
| GHCR OCI charts | **None.** Argo CD still has to be told the repo is OCI (`enableOCI`), which the non-secret `configs.repositories` entry above does. |
| Git repo (values, gitops) | None while the GitHub repo is public (plain HTTPS clone). |
| Images | None: nodes pull anonymously. |

If the registry ever has to be private, switch to ECR (D-45): Argo CD then needs a repository Secret (label
`argocd.argoproj.io/secret-type: repository`) created by Terraform from SSM, never from git, and the node role needs
ECR pull permissions.

## 6. EKS via Terraform (D-46)

```text
infra/terraform/
├── bootstrap/          # applied once, never destroyed by eks-down (D-46); its own small state
│   └── main.tf         # S3 state bucket (private, BPA, versioned, SSE-KMS, restricted policy), aws_budgets_budget,
│                       #   aws_ssm_parameter names (placeholder value, lifecycle ignore_changes = [value])
└── eks/
    ├── versions.tf     # terraform >= 1.11; aws, kubernetes, helm, kubectl providers pinned
    ├── backend.tf      # S3 backend, use_lockfile = true (no DynamoDB table)
    ├── variables.tf    outputs.tf     terraform.tfvars.example
    ├── vpc.tf          # VPC /16, 2 public subnets (EKS needs 2 AZs), IGW, route table; no NAT, no private subnets
    ├── eks.tf          # cluster, IAM role, OIDC provider (for IRSA), public endpoint limited to api_allowed_cidrs
    ├── nodegroup.tf    # 1 managed group: t4g.medium, SPOT, min 1 / max 2 / desired 1, ONE subnet (one AZ)
    ├── addons.tf       # vpc-cni (prefix delegation on), coredns, kube-proxy, aws-ebs-csi-driver (IRSA, controller replicas 1)
    ├── storage.tf      # StorageClass gp3 (default, WaitForFirstConsumer, reclaim Delete); unset gp2 default
    ├── secrets.tf      # namespace agentpay, kubernetes_secret agentpay-secrets from aws_ssm_parameter (D-48)
    ├── argocd.tf       # helm_release argo-cd + kubectl_manifest root Application (D-50)
    └── lb-controller.tf # count = var.enable_ingress ? 1 : 0: IRSA role + AWS Load Balancer Controller release
```

**Two root modules (D-46).** `bootstrap` holds what must outlive a cluster and costs nothing per hour: the state
bucket, the Budgets alarm and the SSM parameter names. `eks` holds everything that bills by the hour and is the only
module `make eks-down` destroys.

**Remote state (D-46).** The bucket is private with Block Public Access on, versioned, SSE-KMS encrypted, and has a
bucket policy limited to the operator's IAM principal, because state contains the secret values (below).
Terraform ≥ 1.11 locks with an S3 lock object, so no DynamoDB table:

```hcl
# infra/terraform/eks/backend.tf
terraform {
  backend "s3" {
    bucket       = "agentpay-tfstate-<account-id>"
    key          = "eks/terraform.tfstate"
    region       = "us-east-1"
    encrypt      = true
    kms_key_id   = "alias/agentpay-tfstate"   # SSE-KMS key created in bootstrap
    use_lockfile = true
  }
}
```

**EBS CSI with IRSA (D-46).** The driver's controller service account assumes a role that has only
`AmazonEBSCSIDriverPolicy`; the node role gets nothing extra, and no Pod Identity agent DaemonSet runs.

```hcl
resource "aws_iam_role" "ebs_csi" {
  name = "${var.cluster_name}-ebs-csi"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = aws_iam_openid_connect_provider.eks.arn }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = { StringEquals = {
        "${local.oidc_host}:sub" = "system:serviceaccount:kube-system:ebs-csi-controller-sa"
        "${local.oidc_host}:aud" = "sts.amazonaws.com"
      } }
    }]
  })
}
resource "aws_iam_role_policy_attachment" "ebs_csi" {
  role       = aws_iam_role.ebs_csi.name
  policy_arn = "arn:aws:iam::aws:policy/service-role/AmazonEBSCSIDriverPolicy"
}
resource "aws_eks_addon" "ebs_csi" {
  cluster_name             = aws_eks_cluster.this.name
  addon_name               = "aws-ebs-csi-driver"
  service_account_role_arn = aws_iam_role.ebs_csi.arn
  configuration_values     = jsonencode({ controller = { replicaCount = 1 } })
}
```

**Budget alarm (D-46, required).** Lives in `bootstrap/`, so it keeps watching after `make eks-down` (an orphaned
volume or ALB would otherwise bill unwatched):

```hcl
resource "aws_budgets_budget" "monthly" {
  name         = "agentpay-monthly"
  budget_type  = "COST"
  limit_amount = var.budget_usd          # default "30"
  limit_unit   = "USD"
  time_unit    = "MONTHLY"
  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = 50
    threshold_type             = "PERCENTAGE"
    notification_type          = "ACTUAL"
    subscriber_email_addresses = [var.budget_email]
  }
  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = 100
    threshold_type             = "PERCENTAGE"
    notification_type          = "FORECASTED"
    subscriber_email_addresses = [var.budget_email]
  }
}
```

**Secrets from SSM (D-48).** `bootstrap` declares the parameters; their values are set once by hand (§8); the `eks`
module reads them and writes the only Secret the charts reference:

```hcl
locals { secret_keys = ["POSTGRES_PASSWORD", "DATABASE_URL", "AGENTPAY_ADMIN_TOKEN", "AGENTPAY_MASTER_KEY"] }

data "aws_ssm_parameter" "secret" {
  for_each        = toset(local.secret_keys)
  name            = "/agentpay/${var.env}/${each.key}"   # env = "eks"
  with_decryption = true
}
resource "kubernetes_namespace" "agentpay" { metadata { name = "agentpay" } }
resource "kubernetes_secret" "agentpay" {
  metadata {
    name      = "agentpay-secrets"
    namespace = kubernetes_namespace.agentpay.metadata[0].name
  }
  data = { for k, p in data.aws_ssm_parameter.secret : k => p.value }
}
```

> **The secret values land in Terraform state** (both the data sources and the Secret). That is why the state
> bucket is private, Block Public Access on, SSE-KMS encrypted, versioned, with a bucket policy limited to the
> operator's IAM principal (D-46); noncurrent versions expire after 30 days so a rotated value doesn't live forever. Git and Argo CD never
> see a secret value. To rotate: update the SSM parameter, `terraform apply`, then restart the pods that read it.

**Argo CD and the root app (D-50).**

```hcl
resource "helm_release" "argocd" {
  name             = "argocd"
  namespace        = "argocd"
  create_namespace = true
  repository       = "https://argoproj.github.io/argo-helm"
  chart            = "argo-cd"
  version          = var.argocd_chart_version     # exact pin in terraform.tfvars; bumped only by PR
  values           = [file("${path.module}/../../gitops/argocd-values.yaml")]
  wait             = true
  depends_on       = [aws_eks_node_group.main, aws_eks_addon.ebs_csi]
}

# kubectl_manifest, not kubernetes_manifest: the latter needs the Application CRD to exist at plan time,
# which fails on the first apply.
resource "kubectl_manifest" "root_app" {
  yaml_body  = file("${path.module}/../../gitops/eks/root.yaml")
  depends_on = [helm_release.argocd, kubernetes_secret.agentpay]
}
```

Design notes:

- **Public subnets, no NAT.** Nodes get public IPs to pull from GHCR, clone from GitHub and reach the
  facilitator/RPC; their security group allows no inbound from the internet. Saves the ~USD 33/month NAT gateway
  (D-07).
- **One AZ for nodes.** EBS volumes are zonal; keeping the node group in one subnet means a replaced Spot node can
  always reattach the Postgres and NATS volumes. Multi-AZ HA is out of scope (D-07, D-47).
- **Max pods.** Prefix delegation is required (§3.4): 18 pods steady against a default limit of 17.
- **Argo CD is not self-managed.** Upgrading it means bumping `argocd_chart_version` and `terraform apply`.

| Variable | Default | Output |
|----------|---------|--------|
| `region` | `us-east-1` | `cluster_name` |
| `cluster_name` | `agentpay` | `cluster_endpoint` |
| `cluster_version` | current standard-support version (avoid extended-support fees) | `kubeconfig_command` |
| `node_instance_type` / `capacity_type` | `t4g.medium` / `SPOT` | `node_group_name` |
| `node_min` / `node_max` / `node_desired` | `1` / `2` / `1` | `storage_class` (`gp3`) |
| `api_allowed_cidrs` | your IP `/32` | `vpc_id` |
| `env` | `eks` (SSM prefix `/agentpay/eks/`) | `argocd_port_forward_command` |
| `argocd_chart_version` | exact version, no default | `argocd_admin_password_command` |
| `enable_ingress` | `false` | `lb_controller_enabled` |
| `budget_usd` / `budget_email` (bootstrap) | `30` / required | `state_bucket` |

### 6.1 Bootstrap order

```mermaid
flowchart LR
    B["once: terraform apply<br/>bootstrap/ (state bucket,<br/>budget alarm)"] --> S["once: put SSM<br/>SecureStrings (§8)"]
    S --> TF["make eks-up:<br/>terraform apply eks/<br/>VPC, EKS, node, add-ons"]
    TF --> SECR["namespace agentpay +<br/>agentpay-secrets"]
    SECR --> ARGO["helm_release argo-cd"]
    ARGO --> ROOT["kubectl_manifest root"]
    ROOT --> P["wave 0: agentpay-platform<br/>Healthy"]
    P --> A["wave 1: agentpay<br/>PreSync migrate → pods → PostSync smoke"]
```

```bash
terraform -chdir=infra/terraform/bootstrap init && terraform -chdir=infra/terraform/bootstrap apply   # once per account
AGENTPAY_AWS_ACCOUNT_ID=123456789012 make eks-up  # terraform -chdir=infra/terraform/eks init/apply; aws eks update-kubeconfig --name agentpay
make argocd-password    # prints the initial admin password
make argocd-ui          # port-forward https://localhost:8443; watch root → platform → agentpay go Synced/Healthy
kubectl -n agentpay port-forward svc/agentpay-web 3000:3000      # dashboard
```

Replace the sample account ID with the ID for your personal `agentpay` profile. A cold `make eks-up` takes roughly 15–20 minutes (control plane ≈ 10, node group, then Argo CD syncs in a few
minutes). Rotate the admin password once (`argocd account update-password`), then delete
`argocd-initial-admin-secret`.

### 6.2 Day-2 operations

| Task | How |
|------|-----|
| **Release** | Tag `vX.Y.Z` → CI builds and pushes → CI opens the bump PR → review and merge. Argo CD syncs within `timeout.reconciliation` (3 min) or immediately with `argocd app sync root`. |
| **Rollback** | `git revert` the bump commit and merge. Argo CD syncs the previous chart version; migrations are additive, so older pods run on the newer schema (§4). The Argo CD UI "Rollback" button is unavailable while auto-sync is on, by design. |
| **Values change** | PR to `infra/helm/<chart>/values-eks.yaml`; merge = deploy. |
| **Drift** | A `kubectl edit`/`scale` on a managed object is reverted by self-heal within seconds. Manual changes go through git. |
| **Pause syncing** (debugging) | Disabling auto-sync on a child app is itself drift: the root app self-heals it back. Commit the change to `infra/gitops/eks/apps/*.yaml`, or pause the root first: `argocd app set root --sync-policy none`, then the child. Re-enable afterwards. |
| **Inspect / force sync** | `make argocd-ui`, then `argocd login localhost:8443 --insecure --username admin`, `argocd app get agentpay`, `argocd app diff agentpay`, `argocd app sync agentpay`. |
| **Failed migrate** | The PreSync Job fails, the sync stops before any pod is replaced, the old pods keep serving. Fix forward with a new tag. `kubectl -n agentpay logs job/agentpay-migrate`. |
| **Testnet payment check** (WBS 6.5.2) | **Local only (D-51):** EKS stays on the mock facilitator. Run `FACILITATOR=public make up` + `make testnet-smoke` on the laptop and record the tx hash. |
| **Secret rotation** | Update SSM, `terraform apply`, `kubectl -n agentpay rollout restart deploy` (rollouts are not drift: Argo CD ignores the restart annotation change). |

### 6.3 Teardown (`make eks-down`, D-50, WBS 6.5.5)

Order matters: objects created from inside the cluster (ALB, EBS volumes) are not in Terraform state and would
block VPC deletion or keep billing if the cluster disappears first. So the root Application goes first, and
`terraform destroy` runs on `eks` only once nothing in-cluster still owns an AWS resource.

```bash
make db-dump                                              # optional: pg_dump copied to the laptop (testnet data is disposable)
kubectl -n argocd delete application root --cascade=foreground --wait   # finalizers: child apps → Ingress (ALB) → workloads
kubectl -n argocd wait --for=delete application --all --timeout=10m
kubectl -n agentpay delete pvc --all --wait               # claims left behind (StatefulSet claims, Prune=false); reclaim Delete removes the EBS volumes
kubectl wait --for=delete pv --all --timeout=5m           # volumes really gone
aws elbv2 describe-load-balancers --query "LoadBalancers[?contains(LoadBalancerName,'agentpay')]"   # expect [] (only if ingress was on)
terraform -chdir=infra/terraform/eks destroy             # Argo CD, secret, add-ons, node group, cluster, VPC
aws ec2 describe-volumes --filters Name=tag:kubernetes.io/cluster/agentpay,Values=owned   # expect []
```

The gp3 StorageClass reclaim policy is `Delete`, so deleting a claim deletes its EBS volume; any volume found with
`Retain` is deleted explicitly. `prune: false` on PVCs only protects data from an accidental deletion in git while
the cluster lives; it does not survive teardown, by design. The state bucket, the SSM parameters and the budget
alarm (`bootstrap/`) stay.

### 6.4 Destroy after the demo

The control plane bills by the hour whether or not anything runs. Bring the cluster up for a demo or the M7 run,
capture evidence (`make audit`, `make demo` output, screenshots; the testnet tx hash comes from the local run), then `make eks-down`
the same day.

### 6.5 Cost (estimate)

Rough **estimate** for `us-east-1`, on-demand list prices as of late 2026; Spot prices move. Check the AWS pricing
pages before relying on it.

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
| Always on: S3 state bucket (a few KiB) + AWS Budgets (first two budgets free) | ≈ 0 | < 0.05 |
| Optional ALB (`enable_ingress`) | + ≈ 0.025 + LCU | + ≈ 18 |
| If a second Spot node is ever running (Spot replacement overlap) | + ≈ 0.015 | — |

A 4-hour demo costs roughly USD 0.50. Forgetting `make eks-down` for a month costs ~USD 90; the USD 30 budget
alarm emails you long before that.

## 7. kind rehearsal (`make kind-argocd`)

Run `make kind-argocd` from a pushed branch. It uses a dedicated `kind-agentpay-argocd` cluster, installs
the pinned Argo CD chart with the shared values, applies the sandbox Secret, and applies the kind root Application.
Set `BRANCH` to select another pushed branch. The pinned OCI artifacts must be public before the Applications can sync.
The app chart's demo setting controls the admin demo routes, the internal mock scenarios, and the web entry at runtime.

`infra/gitops/kind/apps/` mirrors `eks/apps/`: same multi-source Applications, same pinned GHCR chart versions,
same waves, but `$values/infra/helm/<chart>/values-kind.yaml`, with `image.pullPolicy: IfNotPresent` set in the
kind Application's `helm.valuesObject` so the published multi-arch images are pulled from GHCR. What it proves:
waves order correctly, the PreSync migrate runs against a ready Postgres, self-heal reverts a `kubectl scale`, a
revert rolls back, and deleting `root` cleans up. For an unreleased chart, the Helm inner loop (`make deploy-kind`)
stays the fast path.

## 8. Secrets, migrations and upgrades

**Secrets on EKS (D-48).** `bootstrap` creates the four parameters with a placeholder and
`ignore_changes = [value]`; set the real values once (not in shell history: read from the git-ignored `.env`):

```bash
for k in POSTGRES_PASSWORD DATABASE_URL AGENTPAY_ADMIN_TOKEN AGENTPAY_MASTER_KEY; do
  aws ssm put-parameter --name "/agentpay/eks/$k" --type SecureString --overwrite \
    --value "$(grep "^$k=" .env | cut -d= -f2-)"
done
```

Terraform turns them into `agentpay-secrets` (§6). For kind, copy
[`infra/kind/env.example`](../infra/kind/env.example) to the git-ignored `.env.k8s`, fill in the master key
with `openssl rand -base64 32`, and run `make k8s-secrets`. The target selects the local
`kind-agentpay` context and the `agentpay` namespace. Override `KIND_CLUSTER`, `K8S_NAMESPACE`,
or `K8S_ENV_FILE` for a named rehearsal.

The charts read the Secret through `envFrom`/`secretKeyRef` and never render secret values; `values*.yaml` and
`infra/gitops/` contain no secrets. `POSTGRES_PASSWORD` is the in-cluster Postgres superuser password (the same
one embedded in `DATABASE_URL`).

**Migrations.** `templates/migrate/job.yaml` in the app chart runs `agentpayd migrate` with
`helm.sh/hook: pre-install,pre-upgrade` (D-44), `hook-weight: "-5"`,
`hook-delete-policy: before-hook-creation,hook-succeeded`, `backoffLimit: 2`. Argo CD maps these to a **PreSync**
hook with the same weight and delete policy, and runs it on every sync of `agentpay`, including the first. Because
the platform chart (wave 0) is Healthy before the app chart syncs, Postgres is always there. A failed migration
stops the sync before any pod is replaced. Pods also refuse traffic until migrations are applied (`/readyz`), so a
skipped hook cannot serve a stale schema. With plain Helm on kind the same annotations behave identically
(install the platform chart first). Migrate hook acceptance: WBS 6.1.6.

**Smoke test (D-50).** Argo CD does not run `helm test` hooks, so each chart ships a **PostSync smoke Job**
(`argocd.argoproj.io/hook: PostSync`, `hook-delete-policy: HookSucceeded`): the platform's checks `pg_isready`,
Redis `PING` and NATS JetStream health; the app's checks `/readyz` on `api` and `gateway` and, when
`mockfacilitator.enabled` (kind and EKS), makes one purchase through the mock facilitator. A failing Job marks the sync
failed. With plain Helm on kind, `make deploy-kind` runs the same Job after install.

**Upgrade order** (one sync of the root app): wave 0 `agentpay-platform` (no-op unless its version or values
changed; a `nats` bump rolls its StatefulSet; PostSync platform smoke) → wave 1 `agentpay`: PreSync `migrate` → `api`, `gateway`, `web`,
`demo-merchant` roll (`maxUnavailable: 0`, `maxSurge: 1`) → `worker` recreated (a few seconds without
relay/consumers; the outbox absorbs it) → PostSync smoke. Postgres and Redis images change only on a deliberate
values change; a Postgres major upgrade is dump/restore, never an in-place sync.

**Python agent against the cluster.** The broker reaches the gateway by cluster DNS (`http://agentpay-gateway:8081`),
so the agent only needs the API:

```bash
kubectl -n agentpay port-forward svc/agentpay-api 8080:8080 &
AGENTPAY_URL=http://localhost:8080 AGENTPAY_API_KEY=apk_test_... python -m agent.research "NVDA outlook"
kubectl -n agentpay port-forward svc/agentpay-gateway 8081:8081   # only for direct x402 clients
```

## 9. Observability on Kubernetes (D-34)

| Signal | kind | EKS |
|--------|------|-----|
| Logs (`slog` JSON) | `kubectl logs -l app.kubernetes.io/part-of=agentpay` | same; no log shipping |
| Metrics `/metrics` | `kubectl port-forward` + `curl` | same |
| Deploy state | Argo CD UI (under `kind-argocd`) | Argo CD UI via `make argocd-ui`: sync status, health, last synced revision |

No monitoring pods run in the cluster: that keeps the node at one `t4g.medium`. Grafana, Tempo and OpenTelemetry
tracing are post-1.0 (D-34).

## Sandbox recovery commands

`agentpayd relay --republish-since 2026-11-29T00:00:00Z` rebuilds a lost event stream from retained,
published outbox rows. Set `DATABASE_URL` and `NATS_URL` for the sandbox. Choose the UTC cutoff for the
affected interval. The commands preserve event ids and consumer deduplication records.

`agentpayd report 2026-11-29` compares a completed UTC day of buyer payments with confirmed USDC transfers.
Set `DATABASE_URL` and `CHAIN_RPC_URL` for the same sandbox. Omitting the date uses the previous UTC day.
The report prints exact unit totals and records any mismatches in PostgreSQL. The [public report evidence](evidence/base-sepolia-daily-report.json) uses confirmed Base Sepolia blocks and a fresh ledger containing zero agents and payments. [Base Sepolia RPC details](https://docs.base.org/get-started/connect-to-base)

## 10. Make targets

Every target below is added in M6; the targets that exist today are listed in [`testing.md` §12](testing.md#12-make-targets-and-ci-matrix).

| Target | Does |
|--------|------|
| `make kind-up` | `kind create cluster --name agentpay`, build images, `kind load docker-image` |
| `make kind-down` | `kind delete cluster --name agentpay` |
| `make kind-argocd` | GitOps rehearsal on kind: Argo CD with `infra/gitops/argocd-values.yaml` + `infra/gitops/kind/root.yaml` at `$(BRANCH)` (§7) |
| `make argocd-ui` | `kubectl -n argocd port-forward svc/argocd-server 8443:443` (works on kind and EKS) |
| `make argocd-password` | `kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' \| base64 -d` |
| `make helm-lint` | `helm dependency build` + `helm lint` for both charts with each values file |
| `make helm-template` | `helm template` × {platform, app} × {default, kind, eks} + `infra/gitops/**` piped to `kubeconform -strict` (Argo CD CRD schemas included) (D-35, D-37) |
| `make chart-push` | `helm package --version $(VERSION)` + `helm push oci://ghcr.io/bibekgupta3333/charts` for both charts (CI on tag) |
| `make k8s-secrets` | Create/update `agentpay-secrets` from `.env.k8s` (kind only, §8) |
| `make deploy-kind` | `helm upgrade --install` platform then app from the local chart dirs with `values-kind.yaml`, then the smoke Jobs (§8) |
| `make deploy-eks` | **Not a Helm install.** Prints the steps (merge the bump PR) and, with `SYNC=1`, runs `argocd app sync root` through `make argocd-ui`'s port-forward to skip the 3-minute poll |
| `make eks-up` | `terraform apply` in `infra/terraform/eks` + `aws eks update-kubeconfig` (Argo CD and the root app included); `bootstrap` is applied once by hand |
| `make db-dump` | Optional, before teardown: `pg_dump` from the Postgres pod copied to the laptop (D-50) |
| `make eks-down` | Delete the root app with cascade, wait until PVCs/volumes and any ALB are gone, `terraform destroy` on `eks` only, check for leftovers (§6.3, WBS 6.5.5) |
