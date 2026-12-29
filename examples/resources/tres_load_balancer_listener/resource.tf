# HTTPS on 443: TLS is terminated on the load balancer, the targets get plain HTTP on 8080.
resource "tres_load_balancer_listener" "https" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "https"
  port             = 443
  target_port      = 8080
  certificate_id   = tres_load_balancer_certificate.site.certificate_id
  sticky           = true # cookie-based session stickiness
}

# HTTP on 80: redirects every request to HTTPS.
resource "tres_load_balancer_listener" "http" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "http"
  port             = 80
  redirect_https   = true
}

# Plain TCP passthrough (any protocol).
resource "tres_load_balancer_listener" "postgres" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 5432
}

# AMQPS passthrough that only the servers of the rabbitmq target group get. Without target_group_id a
# listener uses the default target group.
resource "tres_load_balancer_listener" "amqps" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 5671
  target_group_id  = tres_load_balancer_target_group.rabbitmq.target_group_id
}
