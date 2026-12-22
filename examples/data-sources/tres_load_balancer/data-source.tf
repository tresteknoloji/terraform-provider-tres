data "tres_load_balancer" "web" {
  id = "2c4e6a80-3b5d-4f71-9a2c-4e6f8a0b2c4d"
}

# The listener / target / certificate IDs are the `terraform import` IDs of their resources.
output "listener_ids" {
  value = { for l in data.tres_load_balancer.web.listeners : "${l.protocol}:${l.port}" => l.id }
}
