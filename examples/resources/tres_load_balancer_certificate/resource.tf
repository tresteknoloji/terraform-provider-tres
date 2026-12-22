resource "tres_load_balancer_certificate" "site" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "example.com"
  certificate_pem  = file("${path.module}/certs/example.com.fullchain.pem") # leaf + intermediates
  private_key_pem  = file("${path.module}/certs/example.com.key")           # unencrypted PEM key
}

# Renewing: point the files at the new certificate — Terraform uploads it as a new certificate and
# recreates the https listeners that use it.

output "certificate_domains" {
  value = tres_load_balancer_certificate.site.domains
}
