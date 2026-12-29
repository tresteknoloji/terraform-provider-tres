# Import a rule as <load_balancer_id>/<rule_id>. The IDs are listed by the tres_load_balancer data
# source (rules[*].id) or GET /api/v1/load-balancers/<id> (listeners[*].rules).
terraform import tres_load_balancer_rule.kibana 2c4e6a80-3b5d-4f71-9a2c-4e6f8a0b2c4d/3f9a6c21-8d4e-4b7a-a1c5-9e2f0b6d4c18
