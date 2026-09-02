data "tres_kubernetes" "app" {
  id = "3a4b5c6d-7e8f-9a0b-1c2d-3e4f5a6b7c8d"
}

output "cluster_status" {
  value = data.tres_kubernetes.app.status
}

output "cluster_endpoint" {
  value = data.tres_kubernetes.app.api_endpoint
}
