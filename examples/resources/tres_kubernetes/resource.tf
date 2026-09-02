# A managed Kubernetes cluster. The control plane is operated for you:
# a single control node is free; ha = true runs 3 control nodes (2 billed).
resource "tres_kubernetes" "app" {
  name     = "app-cluster"
  plan_id  = 1          # control-plane tier — GET /kubernetes-types
  location = "tr-ist-1" # region — GET /locations
  version  = "1.35"     # optional — omit for the latest supported
  ha       = true       # 3 control nodes (HA); false = single free control node

  # Worker pool (custom-sized, pay-as-you-go)
  worker_vcpu    = 2
  worker_ram_mb  = 4096
  worker_disk_gb = 40
  worker_count   = 2

  # Optional: scale the worker pool automatically by pod demand
  autoscale_enabled = true
  min_nodes         = 2
  max_nodes         = 5

  # With autoscaling, let the autoscaler own the node count:
  lifecycle {
    ignore_changes = [worker_count]
  }
}

output "cluster_endpoint" {
  value = tres_kubernetes.app.api_endpoint
}

# kubeconfig is populated once the cluster is active (write it to a file to use kubectl).
output "kubeconfig" {
  value     = tres_kubernetes.app.kubeconfig
  sensitive = true
}
