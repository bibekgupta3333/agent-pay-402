variable "aws_account_id" {
  description = "Allowed personal AWS account ID."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{12}$", var.aws_account_id))
    error_message = "Supply the 12-digit personal AWS account ID."
  }
}

variable "operator_arn" {
  description = "IAM role or user ARN in the personal account used by the agentpay profile."
  type        = string

  validation {
    condition     = can(regex("^arn:aws:iam::${var.aws_account_id}:(role|user)/[^*?]+$", var.operator_arn))
    error_message = "Use a specific IAM role or user ARN in the allowed account."
  }
}

variable "region" {
  description = "AWS region for the state bucket and KMS key."
  type        = string
  default     = "us-east-1"
}

variable "budget_usd" {
  description = "Monthly personal account budget in USD."
  type        = number
  default     = 30

  validation {
    condition     = var.budget_usd > 0
    error_message = "The monthly budget must be positive."
  }
}

variable "budget_email" {
  description = "Address for actual and forecast budget notifications."
  type        = string
  sensitive   = true

  validation {
    condition     = can(regex("^[^[:space:]@]+@[^[:space:]@]+$", var.budget_email))
    error_message = "Supply an email address for budget notifications."
  }
}
