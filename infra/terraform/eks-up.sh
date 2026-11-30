#!/usr/bin/env bash
set -euo pipefail

if [[ ${AWS_PROFILE:-agentpay} != agentpay || ${AWS_DEFAULT_PROFILE:-agentpay} != agentpay ]]; then
  echo "EKS uses the 'agentpay' personal AWS profile." >&2
  exit 2
fi
if [[ ! ${AGENTPAY_AWS_ACCOUNT_ID:-} =~ ^[0-9]{12}$ ]]; then
  echo "Set AGENTPAY_AWS_ACCOUNT_ID to the personal AWS account ID." >&2
  exit 2
fi

export AWS_PROFILE=agentpay AWS_DEFAULT_PROFILE=agentpay
unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_SECURITY_TOKEN \
  AWS_ROLE_ARN AWS_WEB_IDENTITY_TOKEN_FILE
account=$(aws sts get-caller-identity --profile agentpay --query Account --output text)
if [[ "$account" != "$AGENTPAY_AWS_ACCOUNT_ID" ]]; then
  echo "The profile identity does not match the allowed personal AWS account." >&2
  exit 2
fi

eks=(terraform -chdir=infra/terraform/eks)
"${eks[@]}" init -backend-config=eks.backend.hcl
"${eks[@]}" apply -var="aws_account_id=$AGENTPAY_AWS_ACCOUNT_ID"
cluster=$("${eks[@]}" output -raw cluster_name)
region=$("${eks[@]}" output -raw region)
aws eks update-kubeconfig --name "$cluster" --region "$region" --profile agentpay
