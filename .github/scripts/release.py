#!/usr/bin/env python3
"""Validate release tags and prepare an exact GitOps version diff."""

import argparse
import difflib
from pathlib import Path
import re
import sys

import yaml

ROOT = Path(__file__).resolve().parents[2]
CHARTS = ("agentpay-platform", "agentpay")
REGISTRY = "ghcr.io/bibekgupta3333"
CHART_REPO = f"{REGISTRY}/charts"

# SemVer 2.0.0, including exact prereleases and build metadata.
NUMBER = r"(?:0|[1-9][0-9]*)"
PRERELEASE_ID = rf"(?:{NUMBER}|[0-9]*[A-Za-z-][0-9A-Za-z-]*)"
SEMVER = re.compile(
    rf"{NUMBER}\.{NUMBER}\.{NUMBER}"
    rf"(?:-{PRERELEASE_ID}(?:\.{PRERELEASE_ID})*)?"
    r"(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?"
)


def release_version(tag):
    version = tag.removeprefix("v")
    # The same version must work as a Docker tag and a Helm chart version.
    if not tag.startswith("v") or not SEMVER.fullmatch(version) or "+" in version or len(version) > 128:
        raise ValueError(f"expected v-prefixed SemVer usable as a Docker tag, got {tag!r}")
    if any(int(part) >= 2**64 for part in version.split("-", 1)[0].split(".")):
        raise ValueError(f"numeric version segment exceeds Helm's range in {tag!r}")
    return version


def mapping(node):
    if not isinstance(node, yaml.MappingNode):
        raise ValueError("expected a YAML mapping")
    fields = {}
    for key, value in node.value:
        if not isinstance(key, yaml.ScalarNode) or key.value in fields:
            raise ValueError("expected unique scalar YAML keys")
        fields[key.value] = value
    return fields


def string(node):
    if not isinstance(node, yaml.ScalarNode) or node.tag != "tag:yaml.org,2002:str":
        raise ValueError("expected a YAML string")
    return node.value


def bump_manifest(original, chart, version):
    # This also keeps aliases from sharing a version scalar with another field.
    if any(isinstance(token, yaml.AliasToken) for token in yaml.scan(original)):
        raise ValueError("release manifests must not use YAML aliases")
    document = mapping(yaml.compose(original, Loader=yaml.SafeLoader))
    if string(document["kind"]) != "Application":
        raise ValueError("expected an Argo CD Application")
    sources = mapping(document["spec"])["sources"]
    if not isinstance(sources, yaml.SequenceNode):
        raise ValueError("expected a list of Application sources")
    chart_sources = []
    for node in sources.value:
        source = mapping(node)
        if string(source["repoURL"]) == CHART_REPO and string(source["chart"]) == chart:
            chart_sources.append(source)
    if len(chart_sources) != 1:
        raise ValueError(f"expected exactly one {chart} source from {CHART_REPO}")

    source = chart_sources[0]
    pins = [source["targetRevision"]]
    if chart == "agentpay":
        image = source["helm"]
        for key in ("valuesObject", "image"):
            image = mapping(image)[key]
        fields = mapping(image)
        if string(fields["registry"]) != REGISTRY:
            raise ValueError(f"expected app image registry {REGISTRY}")
        pins.append(fields["tag"])

    # Replace just the scalar spans so comments, formatting and Git refs survive.
    updated = original
    for pin in sorted(pins, key=lambda node: node.start_mark.index, reverse=True):
        current = string(pin)
        quote = pin.style or ""
        start, end = pin.start_mark.index, pin.end_mark.index
        if not SEMVER.fullmatch(current) or quote not in ('"', "'", ""):
            raise ValueError(f"expected an exact inline SemVer pin, got {current!r}")
        if original[start:end] != f"{quote}{current}{quote}":
            raise ValueError("expected a plain or quoted version scalar")
        updated = updated[:start] + f"{quote}{version}{quote}" + updated[end:]
    return updated


def bump_gitops(root, version, write=False):
    changes = {}
    for environment in ("kind", "eks"):
        for chart in CHARTS:
            path = Path("infra/gitops") / environment / "apps" / f"{chart}.yaml"
            original = (root / path).read_bytes().decode("utf-8")
            try:
                updated = bump_manifest(original, chart, version)
            except (KeyError, ValueError, yaml.YAMLError) as error:
                raise ValueError(f"{path}: {error}") from error
            if original != updated:
                changes[path] = (original, updated)

    # Validate every manifest before changing any of them.
    for path, (original, updated) in changes.items():
        if write:
            (root / path).write_bytes(updated.encode("utf-8"))
        else:
            sys.stdout.writelines(difflib.unified_diff(
                original.splitlines(keepends=True), updated.splitlines(keepends=True),
                fromfile=f"a/{path}", tofile=f"b/{path}",
            ))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("version", help="print the tag without its v prefix").add_argument("tag")
    bump = commands.add_parser("bump", help="preview the exact GitOps bump")
    bump.add_argument("tag")
    bump.add_argument("--write", action="store_true", help="edit the four Application files")
    args = parser.parse_args()
    try:
        version = release_version(args.tag)
        if args.command == "version":
            print(version)
        else:
            bump_gitops(ROOT, version, write=args.write)
    except (OSError, ValueError) as error:
        parser.exit(1, f"Release input rejected: {error}\n")


if __name__ == "__main__":
    main()
