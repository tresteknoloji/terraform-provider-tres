data "tres_firewall" "web" {
  id = "3a2b1c0d-4e5f-6a7b-8c9d-0e1f2a3b4c5d"
}

# Where the firewall is applied.
output "firewall_servers" {
  value = data.tres_firewall.web.server_ids
}

output "firewall_load_balancers" {
  value = data.tres_firewall.web.load_balancer_ids
}
