# A Tres server behind the load balancer.
resource "tres_load_balancer_target" "web" {
  count            = 2
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.web[count.index].id
}

# Any IP address, on its own port and with a higher weight.
resource "tres_load_balancer_target" "external" {
  load_balancer_id = tres_load_balancer.web.id
  ip               = "203.0.113.10"
  port             = 8443
  weight           = 3
}
