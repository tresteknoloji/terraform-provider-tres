# kibana.example.com on the https listener goes to the Kibana group; all other traffic on the port goes
# to the listener's own group. Every certificate of the load balancer is offered by SNI, so add one for
# kibana.example.com as well.
resource "tres_load_balancer_rule" "kibana" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.https.listener_id
  host             = "kibana.example.com"
  target_group_id  = tres_load_balancer_target_group.kibana.target_group_id
}

# A path prefix on a domain, checked before the other rules (lower priority first).
resource "tres_load_balancer_rule" "es_api" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.https.listener_id
  host             = "es.example.com"
  path             = "/_api"
  priority         = 5
  target_group_id  = tres_load_balancer_target_group.es.target_group_id
}

# On a tcp listener a rule matches the TLS SNI name only: the encrypted traffic passes through to the
# servers, which keep their own certificates.
resource "tres_load_balancer_rule" "mq" {
  load_balancer_id = tres_load_balancer.web.id
  listener_id      = tres_load_balancer_listener.amqps.listener_id
  host             = "*.mq.example.com"
  target_group_id  = tres_load_balancer_target_group.rabbitmq.target_group_id
}
