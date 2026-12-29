# Elasticsearch and Kibana behind one load balancer on port 443: each service gets a target group with
# the port its servers listen on. The https listener sends its traffic to "es", and a rule sends
# kibana.example.com to "kibana" (see tres_load_balancer_rule).
resource "tres_load_balancer_target_group" "es" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "es"
  port             = 9200 # on the servers; the listener's own port stays 443
  health_mode      = "http"
  health_path      = "/_cluster/health"
  health_expect    = "200"

  # Lets Terraform point listeners and rules to another group before this one is deleted.
  lifecycle {
    create_before_destroy = true
  }
}

resource "tres_load_balancer_target_group" "kibana" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "kibana"
  port             = 5601

  lifecycle {
    create_before_destroy = true
  }
}

# One listener per service port, each with its own servers: without a port on the group, the
# listener's target port is used.
resource "tres_load_balancer_target_group" "rabbitmq" {
  load_balancer_id = tres_load_balancer.web.id
  name             = "rabbitmq"

  lifecycle {
    create_before_destroy = true
  }
}
