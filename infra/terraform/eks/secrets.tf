locals {
  secret_keys = toset(["POSTGRES_PASSWORD", "DATABASE_URL", "AGENTPAY_ADMIN_TOKEN", "AGENTPAY_MASTER_KEY"])
}

data "aws_ssm_parameter" "agentpay" {
  for_each = local.secret_keys

  name            = "/agentpay/eks/${each.key}"
  with_decryption = true

  lifecycle {
    postcondition {
      condition     = self.type == "SecureString"
      error_message = "AgentPay credentials must be stored as SSM SecureString parameters."
    }
  }
}

resource "kubernetes_namespace_v1" "agentpay" {
  metadata {
    name = "agentpay"
  }

  depends_on = [aws_eks_node_group.main]
}

resource "kubernetes_secret_v1" "agentpay" {
  metadata {
    name      = "agentpay-secrets"
    namespace = kubernetes_namespace_v1.agentpay.metadata[0].name
  }

  data = { for key, parameter in data.aws_ssm_parameter.agentpay : key => parameter.value }
  type = "Opaque"
}
