# Plain TCP: frontend 5671 → backend 5671 (TLS terminated on the backends).
resource "tres_load_balancer_listener" "amqps" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "tcp"
  port             = 5671
}

# HTTPS terminated on the load balancer, forwarded to plain HTTP on 8080.
resource "tres_load_balancer_listener" "https" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "https"
  port             = 443
  target_port      = 8080
  certificate_id   = tres_load_balancer_certificate.web.certificate_id
  sticky           = true
}

# Redirect HTTP to HTTPS.
resource "tres_load_balancer_listener" "http" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "http"
  port             = 80
  target_port      = 8080
  redirect_https   = true
}
