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
