resource "helm_release" "argocd" {
  name             = "argocd"
  namespace        = "argocd"
  create_namespace = true
  repository       = "https://argoproj.github.io/argo-helm"
  chart            = "argo-cd"
  version          = var.argocd_chart_version
  values           = [file("${path.module}/../../gitops/argocd-values.yaml")]
  wait             = true
  wait_for_jobs    = true
  timeout          = 600

  depends_on = [aws_eks_node_group.main, aws_eks_addon.coredns, kubernetes_storage_class_v1.gp3]
}

# kubectl_manifest defers CRD discovery until apply, after the Helm release installs it.
resource "kubectl_manifest" "root_app" {
  yaml_body         = file("${path.module}/../../gitops/eks/root.yaml")
  server_side_apply = true

  depends_on = [helm_release.argocd, kubernetes_secret_v1.agentpay, kubernetes_annotations.legacy_gp2]
}
