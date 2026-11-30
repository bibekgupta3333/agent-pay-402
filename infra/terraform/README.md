# AgentPay personal EKS sandbox

The `bootstrap` root owns the protected S3 state bucket, its KMS key, and the
monthly budget. Keep its local state separately from the `eks` root. The
`eks` root uses the bucket and native S3 locking, and owns the sandbox
infrastructure and the Argo CD bootstrap.

Both AWS providers select the `agentpay` profile and restrict API calls to the
explicit personal account ID. Use the same personal ID in the EKS backend
configuration. The bootstrap operator ARN must match the IAM role or user
behind the profile. The checked-in example files use sample IDs and IP ranges.

The control plane uses two public subnets, with a restricted public API
endpoint and a private endpoint for nodes. The ARM Spot node group uses only
the first subnet. The EBS CSI and VPC CNI add-ons use dedicated IRSA roles.
Set `demote_legacy_gp2` if the cluster supplies a default `gp2` StorageClass.

Supply the four `/agentpay/eks/*` credentials as SSM SecureString parameters
outside Terraform. The EKS root reads them and supplies the Kubernetes Secret
before creating the root Application. Decrypted values are stored in the
protected EKS state. The Argo CD resources use the GitOps files under
`infra/gitops` and depend on the published OCI artifacts to sync applications.

## Local source validation

From the repository root, with the GitOps manifests present:

```sh
terraform fmt -check -recursive infra/terraform
terraform -chdir=infra/terraform/bootstrap init -backend=false
terraform -chdir=infra/terraform/bootstrap validate
terraform -chdir=infra/terraform/eks init -backend=false
terraform -chdir=infra/terraform/eks validate
```

Backend-disabled init downloads providers from their registries. Validation
does not require cloud credentials.
