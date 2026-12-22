resource "tres_load_balancer_certificate" "web" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "www-example-com-2027"
  certificate      = file("${path.module}/fullchain.pem") # leaf first, then intermediates
  private_key      = file("${path.module}/privkey.pem")   # unencrypted PEM; stored in state

  # A renewed certificate is uploaded before the old one is removed; the API refuses to delete
  # a certificate an https listener still uses, so point the listener at the new one first.
  lifecycle {
    create_before_destroy = true
  }
}

output "certificate_expires_at" {
  value = tres_load_balancer_certificate.web.expires_at
}
