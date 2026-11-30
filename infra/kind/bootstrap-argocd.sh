#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/../.."
env_file=$1
cluster=agentpay-argocd
context="kind-$cluster"
namespace=agentpay
chart_version=10.20.0

if [[ ${BRANCH+x} && ${REVISION+x} ]]; then
  echo "Set only one of BRANCH and REVISION." >&2
  exit 2
fi
if [[ ${BRANCH+x} || ${REVISION+x} ]]; then
  branch=${BRANCH-${REVISION-}}
elif ! branch=$(git symbolic-ref --quiet HEAD); then
  echo "Detached HEAD. Set BRANCH or REVISION to a Git branch." >&2
  exit 2
fi

case "$branch" in
  refs/heads/*) branch=${branch#refs/heads/} ;;
  refs/*) branch='' ;;
esac
revision="refs/heads/$branch"
if [[ $branch == HEAD || $branch == -* ]] || ! git check-ref-format "$revision"; then
  echo "Set BRANCH or REVISION to a valid Git branch name." >&2
  exit 2
fi
if [[ ! -r "$env_file" ]]; then
  echo "Create a readable kind environment file before bootstrapping Argo CD." >&2
  exit 1
fi

# Git rejects backslashes and control characters in refs. Escape quotes for the JSON patch.
json_revision=${revision//\"/\\\"}
root_application=$(kubectl patch --local -f infra/gitops/kind/root.yaml --type merge \
  --patch "{\"spec\":{\"source\":{\"targetRevision\":\"$json_revision\"}}}" -o yaml)

scratch=$(mktemp -d)
trap 'rm -f "$scratch/kubeconfig"; rmdir "$scratch"' EXIT
kubeconfig="$scratch/kubeconfig"
clusters=$(kind get clusters)
if ! grep -Fxq -- "$cluster" <<< "$clusters"; then
  kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --wait 120s
fi
kind get kubeconfig --name "$cluster" > "$kubeconfig"

kubectl_args=(--kubeconfig "$kubeconfig" --context "$context")
# Ignore Helm environment overrides for the API endpoint and credentials.
unset HELM_KUBEAPISERVER HELM_KUBETOKEN HELM_KUBECAFILE HELM_KUBETLS_SERVER_NAME \
  HELM_KUBEINSECURE_SKIP_TLS_VERIFY HELM_KUBEASUSER HELM_KUBEASGROUPS
helm upgrade --install argocd argo-cd --repo https://argoproj.github.io/argo-helm \
  --version "$chart_version" --values infra/gitops/argocd-values.yaml \
  --kubeconfig "$kubeconfig" --kube-context "$context" \
  --namespace argocd --create-namespace --wait --timeout 5m
kubectl "${kubectl_args[@]}" wait --for=condition=Established --timeout=60s \
  crd/applications.argoproj.io
kubectl "${kubectl_args[@]}" create namespace "$namespace" --dry-run=client -o yaml |
  kubectl "${kubectl_args[@]}" apply -f -
KUBECONFIG="$kubeconfig" bash infra/kind/apply-secrets.sh "$cluster" "$namespace" "$env_file"
printf '%s\n' "$root_application" | kubectl "${kubectl_args[@]}" --namespace argocd apply -f -

printf 'Applied the kind root Application in %s at %s.\n' "$context" "$revision"
