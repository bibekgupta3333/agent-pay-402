variable "aws_account_id" {
  description = "Allowed personal AWS account ID. Use the same account for the S3 backend."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{12}$", var.aws_account_id))
    error_message = "Supply the 12-digit personal AWS account ID."
  }
}

variable "region" {
  description = "AWS region for EKS."
  type        = string
  default     = "us-east-1"
}

variable "cluster_name" {
  description = "Name of the sandbox EKS cluster."
  type        = string
  default     = "agentpay"

  validation {
    condition     = can(regex("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,55}$", var.cluster_name))
    error_message = "Use an EKS cluster name up to 56 characters to leave room for IAM role suffixes."
  }
}

variable "cluster_version" {
  description = "Kubernetes minor version in EKS standard support."
  type        = string
  default     = "1.35"

  validation {
    condition     = can(regex("^1\\.[0-9]+$", var.cluster_version))
    error_message = "Use a Kubernetes minor version such as 1.35."
  }
}

variable "availability_zones" {
  description = "Two distinct AZ names in the region. Worker nodes use only the first AZ."
  type        = tuple([string, string])

  validation {
    condition     = length(distinct(var.availability_zones)) == 2
    error_message = "Supply two different AZ names."
  }
}

variable "api_allowed_cidrs" {
  description = "Operator IPv4 CIDRs allowed to reach the public Kubernetes API endpoint."
  type        = set(string)

  validation {
    condition = length(var.api_allowed_cidrs) > 0 && alltrue([
      for cidr in var.api_allowed_cidrs : can(cidrnetmask(cidr)) && !endswith(cidr, "/0")
    ])
    error_message = "Specify one or more IPv4 CIDRs, each narrower than /0."
  }
}

variable "argocd_chart_version" {
  description = "Exact Argo CD Helm chart version used with the shared GitOps values."
  type        = string
  default     = "10.20.0"

  validation {
    condition     = can(regex("^(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$", var.argocd_chart_version))
    error_message = "Pin the Argo CD chart to an exact stable SemVer."
  }
}

variable "demote_legacy_gp2" {
  description = "Clear the default annotation on gp2 if the cluster supplies that legacy StorageClass."
  type        = bool
  default     = false
}
