# Import a certificate as <load_balancer_id>/<certificate_id>. The certificate IDs are listed by the
# tres_load_balancer data source (certificates[*].id). The PEMs are never returned by the API — they
# are taken from your configuration on the next apply.
terraform import tres_load_balancer_certificate.site 2c4e6a80-3b5d-4f71-9a2c-4e6f8a0b2c4d/9f8e7d6c-5b4a-4321-8fed-cba987654321
