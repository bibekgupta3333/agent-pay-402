#!/usr/bin/env bash
set -euo pipefail

cluster=$1
namespace=$2
env_file=$3

if ! kind get clusters | grep -Fxq -- "$cluster"; then
  echo "Local kind cluster '$cluster' does not exist." >&2
  exit 1
fi
if [[ ! -r "$env_file" ]]; then
  echo "Create a readable kind environment file before applying the Secret." >&2
  exit 1
fi

# Copy only the four fields this sandbox needs, even if the file contains other settings.
secret_fields=$(awk '
  BEGIN {
    required["POSTGRES_PASSWORD"]
    required["DATABASE_URL"]
    required["AGENTPAY_ADMIN_TOKEN"]
    required["AGENTPAY_MASTER_KEY"]
  }
  {
    separator = index($0, "=")
    key = substr($0, 1, separator - 1)
    if (key in required) {
      value = substr($0, separator + 1)
      sub(/\r$/, "", value)
      if (value == "" || key in fields) {
        printf "Missing value or repeated key: %s\n", key > "/dev/stderr"
        failed = 1
      }
      fields[key] = value
    }
  }
  END {
    for (key in required) {
      if (!(key in fields)) {
        printf "Missing key: %s\n", key > "/dev/stderr"
        failed = 1
      }
    }
    if (failed) exit 1
    for (key in fields) print key "=" fields[key]
  }
' "$env_file")

kubectl_args=(--context "kind-$cluster" --namespace "$namespace")
printf '%s\n' "$secret_fields" |
  kubectl "${kubectl_args[@]}" create secret generic agentpay-secrets \
    --from-env-file=/dev/stdin --dry-run=client -o yaml |
  kubectl "${kubectl_args[@]}" apply --server-side --field-manager=agentpay-kind -f -
