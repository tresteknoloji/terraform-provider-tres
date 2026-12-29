# Import a target group as <load_balancer_id>/<target_group_id>. The IDs are listed by the
# tres_load_balancer data source (target_groups[*].id) or GET /api/v1/load-balancers/<id>.
terraform import tres_load_balancer_target_group.es 2c4e6a80-3b5d-4f71-9a2c-4e6f8a0b2c4d/7b1d9e42-6c3a-4f85-9d20-1e5a7c3b9f64
