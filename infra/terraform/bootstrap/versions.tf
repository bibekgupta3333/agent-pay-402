terraform {
  required_version = ">= 1.11, < 2.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.74.0"
    }
  }
}

provider "aws" {
  region              = var.region
  profile             = "agentpay"
  allowed_account_ids = [var.aws_account_id]

  default_tags {
    tags = { Project = "AgentPay" }
  }
}
