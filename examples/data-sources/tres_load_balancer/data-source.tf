data "tres_load_balancer" "web" {
  id = "0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0"
}

output "lb_ipv4" {
  value = data.tres_load_balancer.web.ipv4_address
}
