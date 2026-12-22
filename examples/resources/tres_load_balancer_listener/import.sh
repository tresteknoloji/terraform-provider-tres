# Import a listener as <load_balancer_id>/<listener_id>. The listener IDs are listed by the
# tres_load_balancer data source (listeners[*].id) or GET /api/v1/load-balancers/<id>.
terraform import tres_load_balancer_listener.https 2c4e6a80-3b5d-4f71-9a2c-4e6f8a0b2c4d/42
