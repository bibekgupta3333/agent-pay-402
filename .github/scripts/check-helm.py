#!/usr/bin/env python3
"""Lint and validate the AgentPay charts and GitOps manifests without a cluster."""

from hashlib import sha256
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from urllib.request import urlopen

import yaml

ROOT = Path(__file__).resolve().parents[2]
CHARTS = ("agentpay-platform", "agentpay")
KUBERNETES_VERSION = "1.35.0"
KUBERNETES_SCHEMAS = (
    "https://raw.githubusercontent.com/yannh/kubernetes-json-schema/"
    "e62c03bd5a52fd34ff6ac28d083e2a300e0ae7c1/v1.35.0-standalone-strict"
)
# Exact schema content for the Kubernetes resource kinds used by the charts.
KUBERNETES_SHA256 = {
    "configmap-v1": "e0eaddebd677c08aa092b2da2264d86ac4fc34eed112b9fac2945b3f00c1e9b1",
    "cronjob-batch-v1": "df6e1fe99d94e35944027b7bc4317039f22f49cff40c4eb1dc0b54f02fcf8940",
    "deployment-apps-v1": "46dc7cc4bec2c9a62400491e2b8057635afbfa6838999c518f7bea5c621a989b",
    "ingress-networking-v1": "4e0f63ad84c2bf22565e489d1f4b885ddaa9f6bf7cff1ddd562553760afe4d79",
    "job-batch-v1": "514d04ed5540a4d6354bff1ace0bd5155c98c58bcd33a030d1500427387fa97f",
    "pod-v1": "ab3eec94c85e6b166a62312ddb919fb747a53d1f5701a77befb17419361b52b0",
    "service-v1": "8bf019854daed511e7c174896a898173fa65d88ec5937c687a37303d4cc9351b",
    "statefulset-apps-v1": "da78ed86dce07983c3e54c565def2c2e478fd458155ac7cd56cf671e88e16ee2",
}
# Matches Argo CD chart 10.20.0, used by the GitOps bootstrap values.
ARGOCD_INSTALL = "https://raw.githubusercontent.com/argoproj/argo-cd/v3.6.3/manifests/install.yaml"
ARGOCD_SHA256 = "22b404352546b3bd000cd8354de793e8ca748fc8f3b2798cefe397dc4cafef27"
GIT_REPO = "https://github.com/bibekgupta3333/agent-pay-402.git"

# SemVer 2.0.0, including exact prereleases and build metadata.
NUMBER = r"(?:0|[1-9][0-9]*)"
PRERELEASE_ID = rf"(?:{NUMBER}|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
SEMVER = re.compile(
    rf"{NUMBER}\.{NUMBER}\.{NUMBER}"
    rf"(?:-{PRERELEASE_ID}(?:\.{PRERELEASE_ID})*)?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
)


def verified_download(url, expected_sha256):
    with urlopen(url, timeout=30) as response:
        data = response.read()
    if sha256(data).hexdigest() != expected_sha256:
        raise ValueError(f"SHA-256 mismatch for {url}")
    return data


def strict_schema(schema):
    # CRD structural schemas prune unknown fields unless they opt to preserve them.
    if schema.get("properties") and not schema.get("x-kubernetes-preserve-unknown-fields"):
        schema.setdefault("additionalProperties", False)
    for child in schema.get("properties", {}).values():
        strict_schema(child)
    for key in ("items", "additionalProperties"):
        child = schema.get(key)
        if isinstance(child, dict):
            strict_schema(child)
    for key in ("allOf", "anyOf", "oneOf"):
        for child in schema.get(key, []):
            strict_schema(child)


def prepare_schemas(directory):
    builtins = directory / "kubernetes"
    builtins.mkdir()
    for name, checksum in KUBERNETES_SHA256.items():
        filename = f"{name}.json"
        data = verified_download(f"{KUBERNETES_SCHEMAS}/{filename}", checksum)
        (builtins / filename).write_bytes(data)

    argo = directory / "argoproj.io"
    argo.mkdir()
    release = verified_download(ARGOCD_INSTALL, ARGOCD_SHA256)
    for resource in yaml.safe_load_all(release):
        if not resource or resource.get("kind") != "CustomResourceDefinition":
            continue
        spec = resource["spec"]
        if spec["group"] != "argoproj.io":
            continue
        kind = spec["names"]["kind"].lower()
        for version in spec["versions"]:
            if not version["served"]:
                continue
            schema = version["schema"]["openAPIV3Schema"]
            strict_schema(schema)
            (argo / f"{kind}_{version['name']}.json").write_text(json.dumps(schema))
    return [
        "kubeconform", "-strict", "-summary", "-kubernetes-version", KUBERNETES_VERSION,
        "-schema-location", str(builtins / "{{.ResourceKind}}{{.KindSuffix}}.json"),
        "-schema-location", str(directory / "{{.Group}}" / "{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"),
    ]


def check_charts(scratch, validator):
    helm_env = os.environ.copy()
    for key in ("HELM_CACHE_HOME", "HELM_CONFIG_HOME", "HELM_DATA_HOME"):
        helm_env[key] = str(scratch / key.lower())

    subprocess.run(
        ["helm", "repo", "add", "nats", "https://nats-io.github.io/k8s/helm/charts/"],
        env=helm_env, check=True,
    )
    for name in CHARTS:
        chart = scratch / name
        shutil.copytree(ROOT / "infra/helm" / name, chart, ignore=shutil.ignore_patterns("charts"))
        if name == "agentpay-platform":
            subprocess.run(["helm", "dependency", "build", chart], env=helm_env, check=True)

        # Helm automatically reads values.yaml. Lint and render every overlay as well.
        overlays = sorted(
            path for path in chart.glob("values-*")
            if path.is_file() and path.suffix in (".yaml", ".yml")
        )
        for values in [chart / "values.yaml", *overlays]:
            print(f"Checking {name} with {values.name}", flush=True)
            options = [] if values.name == "values.yaml" else ["--values", values]
            subprocess.run(
                ["helm", "lint", "--strict", chart, "--kube-version", KUBERNETES_VERSION, *options],
                env=helm_env, check=True,
            )
            rendered = subprocess.check_output(
                ["helm", "template", name, chart, "--namespace", "agentpay",
                 "--kube-version", KUBERNETES_VERSION, *options],
                env=helm_env,
            )
            subprocess.run(validator, input=rendered, check=True)


def check_source_revisions(spec, path, name):
    sources = list(spec.get("sources") or [])
    if spec.get("source"):
        sources.append(spec["source"])
    if not sources:
        raise ValueError(f"{path}: {name} has no Application sources")

    for source in sources:
        repo = source.get("repoURL")
        revision = source.get("targetRevision")
        # The root and values-only sources intentionally follow main (deployment.md §5).
        if repo == GIT_REPO and "chart" not in source and revision == "main":
            continue
        if not isinstance(revision, str) or not SEMVER.fullmatch(revision):
            subject = source.get("chart") or repo
            raise ValueError(
                f"{path}: {name} source {subject!r} must pin targetRevision to exact SemVer, got {revision!r}"
            )


def check_gitops(validator):
    directory = ROOT / "infra/gitops"
    bootstrap = directory / "argocd-values.yaml"
    if not isinstance(yaml.safe_load(bootstrap.read_text()), dict):
        raise ValueError(f"{bootstrap.relative_to(ROOT)} must be a Helm values mapping")
    manifests = sorted(
        path for path in directory.rglob("*")
        if path.is_file() and path.suffix in (".yaml", ".yml") and path != bootstrap
    )
    if not manifests:
        raise ValueError("No GitOps manifests found")
    print("Checking GitOps manifests and source revisions", flush=True)
    subprocess.run([*validator, *manifests], check=True)

    for manifest in manifests:
        for resource in yaml.safe_load_all(manifest.read_text()):
            if not resource:
                continue
            if resource.get("apiVersion") != "argoproj.io/v1alpha1":
                continue
            kind = resource.get("kind")
            if kind == "Application":
                spec = resource["spec"]
            elif kind == "ApplicationSet":
                spec = resource["spec"]["template"]["spec"]
            else:
                continue
            check_source_revisions(spec, manifest.relative_to(ROOT), resource["metadata"]["name"])
    print("GitOps revisions passed exact SemVer checks (and the documented Git main refs)", flush=True)


def main():
    with tempfile.TemporaryDirectory(prefix="agentpay-helm-") as scratch:
        directory = Path(scratch)
        validator = prepare_schemas(directory)
        check_charts(directory, validator)
        check_gitops(validator)


if __name__ == "__main__":
    try:
        main()
    except subprocess.CalledProcessError as error:
        sys.exit(f"Helm/GitOps validation failed: {error.cmd[0]} exited with status {error.returncode}")
    except (OSError, ValueError, KeyError, yaml.YAMLError) as error:
        sys.exit(f"Helm/GitOps validation failed: {error}")
