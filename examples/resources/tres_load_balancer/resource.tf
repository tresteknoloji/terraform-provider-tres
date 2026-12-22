resource "tres_load_balancer" "web" {
  name      = "web"
  type      = "LB-1"     # plan name (GET /api/v1/load-balancer-types)
  location  = "tr-ist-1" # region name/slug (GET /api/v1/locations)
  algorithm = "leastconn"
}

# Listeners, targets and certificates are separate resources:
# tres_load_balancer_listener, tres_load_balancer_target, tres_load_balancer_certificate.
# Every argument forces a new load balancer (and a new IP address).

output "lb_ipv4" {
  value = tres_load_balancer.web.ipv4_address
}
