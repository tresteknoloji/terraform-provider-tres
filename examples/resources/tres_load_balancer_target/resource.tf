# Your servers as backends - traffic goes to each server's primary IP.
resource "tres_load_balancer_target" "web" {
  count            = length(tres_server.web)
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.web[count.index].id
}

# Any reachable address (IPv4 or IPv6), with its own port and weight.
resource "tres_load_balancer_target" "standby" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "203.0.113.25"
  port             = 8443
  weight           = 2
}

# The same servers in a target group: they get the traffic of the listeners and rules that use the group.
# The plan's target limit counts each server once, whatever the number of groups.
resource "tres_load_balancer_target" "kibana" {
  count            = length(tres_server.web)
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.web[count.index].id
  target_group_id  = tres_load_balancer_target_group.kibana.target_group_id
}
