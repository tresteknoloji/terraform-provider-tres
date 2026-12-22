data "tres_load_balancer_type" "small" {
  name = "LB-1"
}

output "lb1_limits" {
  value = {
    max_connections = data.tres_load_balancer_type.small.max_connections
    max_targets     = data.tres_load_balancer_type.small.max_targets
    monthly_price   = data.tres_load_balancer_type.small.monthly_price
  }
}
