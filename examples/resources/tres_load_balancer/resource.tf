data "tres_load_balancer_type" "small" {
  name = "LB-1" # plan name (GET /api/v1/load-balancer-types)
}

resource "tres_load_balancer" "web" {
  name               = "web"
  load_balancer_type = data.tres_load_balancer_type.small.name
  location           = "tr-ist-1"    # region name/slug (GET /api/v1/locations)
  algorithm          = "round_robin" # or "leastconn", or "source" (client-IP affinity)
}

# Listeners, targets and TLS certificates are separate resources:
# tres_load_balancer_listener, tres_load_balancer_target and tres_load_balancer_certificate.
# The load balancer itself is not updated in place — changing an argument creates a new one
# (with a new IP address).

output "lb_ipv4" {
  value = tres_load_balancer.web.ipv4_address
}

output "lb_ipv6" {
  value = tres_load_balancer.web.ipv6_address
}
