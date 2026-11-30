#!/usr/bin/env python3
"""Check rendered EKS Helm requests against the t4g.medium budget in deployment.md."""

from dataclasses import dataclass
from decimal import Decimal
from math import ceil
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

import yaml

ROOT = Path(__file__).resolve().parents[2]
MIB = 1024 ** 2
QUANTITY = re.compile(r"([0-9]+(?:\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+|[KMGTPE]i|[numkMGTPE])?")
UNIT_SCALE = {
    "": 1,
    **{unit: Decimal(10) ** exponent for unit, exponent in zip("numkMGTPE", (-9, -6, -3, 3, 6, 9, 12, 15, 18))},
    **{f"{unit}i": 1024 ** exponent for exponent, unit in enumerate("KMGTPE", 1)},
}


@dataclass(frozen=True)
class Requests:
    cpu: Decimal = Decimal(0)  # millicores
    memory: Decimal = Decimal(0)  # bytes
    pods: int = 0

    def __add__(self, other):
        return Requests(self.cpu + other.cpu, self.memory + other.memory, self.pods + other.pods)

    def __sub__(self, other):
        return self + other * -1

    def __mul__(self, count):
        return Requests(self.cpu * count, self.memory * count, self.pods * count)

    def max(self, other):
        return Requests(max(self.cpu, other.cpu), max(self.memory, other.memory), max(self.pods, other.pods))


def quantity(value):
    match = QUANTITY.fullmatch(str(value))
    if not match:
        raise ValueError(f"Unsupported Kubernetes resource quantity: {value!r}")
    amount, suffix = match.groups()
    if suffix and suffix not in UNIT_SCALE:
        return Decimal(amount + suffix)
    return Decimal(amount) * UNIT_SCALE[suffix or ""]


def resources(values):
    return Requests(quantity(values.get("cpu", 0)) * 1000, quantity(values.get("memory", 0)))


def container_requests(container):
    resource_spec = container.get("resources", {})
    return resources(resource_spec.get("limits", {}) | resource_spec.get("requests", {}))


def pod_requests(spec):
    running = sum((container_requests(c) for c in spec["containers"]), Requests())
    sidecars = init_peak = Requests()
    for container in spec.get("initContainers", []):
        request = container_requests(container)
        init_peak = init_peak.max(sidecars + request)
        if container.get("restartPolicy") == "Always":
            sidecars += request
    demand = (running + sidecars).max(init_peak)
    pod_level = spec.get("resources", {}).get("requests", {})
    demand = resources({"cpu": demand.cpu / 1000, "memory": demand.memory} | pod_level)
    demand += resources(spec.get("overhead", {}))
    return Requests(ceil(demand.cpu), ceil(demand.memory), 1)


def deployment_surge(spec, replicas):
    strategy = spec.get("strategy", {})
    if replicas == 0 or strategy.get("type", "RollingUpdate") != "RollingUpdate":
        return 0
    surge = strategy.get("rollingUpdate", {}).get("maxSurge", "25%")
    if isinstance(surge, str) and surge.endswith("%"):
        return ceil(replicas * Decimal(surge[:-1]) / 100)
    return int(surge)


def count(manifests):
    steady = Requests()
    transient = {}
    surges = []
    for doc in manifests:
        if not doc:
            continue
        kind = doc["kind"]
        if kind not in {"Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job", "CronJob", "Pod"}:
            continue
        spec = doc["spec"]
        metadata = doc["metadata"]
        name = metadata["name"]
        if kind == "CronJob":
            if spec.get("suspend", False):
                continue
            spec = spec["jobTemplate"]["spec"]
        if kind in {"Job", "CronJob"}:
            parallelism = spec.get("parallelism", 1)
            active = 0 if spec.get("suspend", False) else min(parallelism, spec.get("completions", parallelism))
            transient[name] = pod_requests(spec["template"]["spec"]) * active
        elif kind == "Pod":
            hooks = metadata.get("annotations", {})
            if "helm.sh/hook" in hooks or "argocd.argoproj.io/hook" in hooks:
                transient[name] = pod_requests(spec)
            else:
                steady += pod_requests(spec)
        else:
            replicas = 1 if kind == "DaemonSet" else spec.get("replicas", 1)
            if replicas == 0:
                continue
            request = pod_requests(spec["template"]["spec"])
            steady += request * replicas
            if kind == "Deployment":
                surges.extend([request] * deployment_surge(spec, replicas))
    return steady, transient, surges


def argo_version():
    # Read the literal pin from the Terraform variable rather than keeping another release pin.
    variables = (ROOT / "infra/terraform/eks/variables.tf").read_text()
    match = re.search(r'^variable "argocd_chart_version" \{[^}]*?^\s*default\s*=\s*"([0-9]+\.[0-9]+\.[0-9]+)"', variables, re.M)
    if not match:
        raise ValueError("Could not read the Argo CD chart pin in the EKS Terraform variables")
    return match[1]


def render(scratch, version):
    env = os.environ | {
        name: str(scratch / name.lower())
        for name in ("HELM_CACHE_HOME", "HELM_CONFIG_HOME", "HELM_DATA_HOME")
    }
    charts = ROOT / "infra/helm"
    platform = scratch / "agentpay-platform"
    shutil.copytree(charts / platform.name, platform, ignore=shutil.ignore_patterns("charts"))
    subprocess.run(
        ["helm", "repo", "add", "nats", "https://nats-io.github.io/k8s/helm/charts/"],
        env=env, check=True, stdout=sys.stderr,
    )
    subprocess.run(["helm", "dependency", "build", platform], env=env, check=True, stdout=sys.stderr)
    app = charts / "agentpay"
    targets = (
        ("Platform", ["agentpay-platform", platform, "-n", "agentpay", "-f", platform / "values-eks.yaml"]),
        ("App", ["agentpay", app, "-n", "agentpay", "-f", app / "values-eks.yaml"]),
        ("Argo CD", ["argocd", "argo-cd", "-n", "argocd", "-f", ROOT / "infra/gitops/argocd-values.yaml",
                    "--repo", "https://argoproj.github.io/argo-helm", "--version", version]),
    )
    return {
        name: count(yaml.safe_load_all(subprocess.check_output(
            ["helm", "template", *options, "--kube-version", "1.35.0"], env=env,
        )))
        for name, options in targets
    }


def row(label, demand):
    memory = Decimal(demand.memory) / MIB
    print(f"{label:<42} {demand.cpu:>7} {format(memory.normalize(), 'f'):>10} {demand.pods:>5}")


def main():
    version = argo_version()
    with TemporaryDirectory(prefix="agentpay-budget-") as scratch:
        rendered = render(Path(scratch), version)

    system = Requests(415, 500 * MIB, 6)
    allocatable = Requests(1930, 3380 * MIB, 110)
    charts = sum((workloads[0] for workloads in rendered.values()), Requests())
    steady = charts + system
    backup = rendered["Platform"][1].get("agentpay-pgdump", Requests())
    migrate = rendered["App"][1].get("agentpay-migrate", Requests())
    surges = rendered["App"][2]
    one_surge = Requests()
    for surge in surges:
        one_surge = one_surge.max(surge)
    documented_overlap = steady + migrate + one_surge + backup
    rollout_overlap = steady + sum(surges, Requests()) + backup

    print(f"EKS Helm renders (Argo CD chart {version}) against the documented t4g.medium budget")
    print(f"{'Requests':<42} {'CPU (m)':>7} {'Memory MiB':>10} {'Pods':>5}")
    for name, (workloads, _, _) in rendered.items():
        row(name, workloads)
    row("Rendered steady subtotal", charts)
    row("EKS add-ons (documented estimate)", system)
    row("Total steady", steady)
    for _, jobs, _ in rendered.values():
        for name, demand in sorted(jobs.items()):
            row(name + " (transient)", demand)
    row("Migrate + one app surge + backup", documented_overlap)
    row("All app rolling surges + backup", rollout_overlap)
    row("Node allocatable (documented estimate)", allocatable)
    headroom = allocatable - documented_overlap.max(rollout_overlap)
    row("Minimum modeled headroom", headroom)
    exceeds_budget = any(request < 0 for request in (headroom.cpu, headroom.memory, headroom.pods))
    print("Modeled scenarios exceed the budget." if exceeds_budget else "Both modeled scenarios fit the budget.")
    print("Check real allocatable and system pod requests after a personal EKS deploy.")
    return int(exceeds_budget)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError, yaml.YAMLError) as error:
        sys.exit(f"Helm budget check failed: {error}")
