# Import a certificate as <load_balancer_id>/<certificate_id>. The PEM bodies cannot be read
# back; the first apply after the import only records them in the state.
terraform import tres_load_balancer_certificate.web 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0/9a8b7c6d-5e4f-3a2b-1c0d-ef9876543210
