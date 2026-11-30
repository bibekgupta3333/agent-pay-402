output "cluster_name" {
  value = aws_eks_cluster.this.name
}

output "region" {
  value = var.region
}

output "cluster_endpoint" {
  value = aws_eks_cluster.this.endpoint
}

output "node_group_name" {
  value = aws_eks_node_group.main.node_group_name
}

output "vpc_id" {
  value = aws_vpc.this.id
}

output "storage_class" {
  value = kubernetes_storage_class_v1.gp3.metadata[0].name
}

output "kubeconfig_command" {
  value = "aws eks update-kubeconfig --name ${aws_eks_cluster.this.name} --region ${var.region} --profile agentpay"
}

output "argocd_port_forward_command" {
  value = "kubectl -n ${helm_release.argocd.namespace} port-forward svc/argocd-server 8080:80"
}
