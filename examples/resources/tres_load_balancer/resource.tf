data "tres_load_balancer_type" "small" {
  name = "LB-1" # plan name (GET /api/v1/load-balancer-types)
}

# Who may reach the listeners. Only the listener ports are ever open; without a firewall they are open
# to everyone. With one, its rules apply to the listener ports only, and unmatched traffic is denied.
resource "tres_firewall" "office" {
  name = "office-only"
  rule = [
    { protocol = "tcp", port = "443", source = "203.0.113.0/24" }, # HTTPS from the office range
  ]
}

resource "tres_load_balancer" "web" {
  name               = "web"
  load_balancer_type = data.tres_load_balancer_type.small.name
  location           = "tr-ist-1"              # region name/slug (GET /api/v1/locations)
  algorithm          = "round_robin"           # or "leastconn", or "source" (client-IP affinity)
  firewall_id        = tres_firewall.office.id # "" removes it; left out = not managed by Terraform
}

# Listeners, targets and TLS certificates are separate resources:
# tres_load_balancer_listener, tres_load_balancer_target and tres_load_balancer_certificate.
# `name` and `firewall_id` are updated in place; changing the type, region or algorithm creates a
# new load balancer (with a new IP address).

output "lb_ipv4" {
  value = tres_load_balancer.web.ipv4_address
}

output "lb_ipv6" {
  value = tres_load_balancer.web.ipv6_address
}
