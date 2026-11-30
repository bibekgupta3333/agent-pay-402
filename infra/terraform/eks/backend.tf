terraform {
  backend "s3" {
    key          = "eks/terraform.tfstate"
    profile      = "agentpay"
    encrypt      = true
    kms_key_id   = "alias/agentpay-tfstate"
    use_lockfile = true
  }
}
