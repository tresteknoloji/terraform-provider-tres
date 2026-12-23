resource "tres_firewall" "web" {
  name = "web"

  # Rules are a list of objects, evaluated by priority (lowest first).
  rule = [
    { protocol = "tcp", port = "80" }, # source defaults to 0.0.0.0/0
    { protocol = "tcp", port = "443" },
    { protocol = "tcp", port = "22", source = "203.0.113.0/24" }, # SSH from the office range only

    # Traffic that matches no rule is ALLOWED. Close everything else with a final deny-all rule:
    { action = "deny", protocol = "any", source = "0.0.0.0/0", priority = 9999 },
  ]
}

# Apply it with firewall_id on servers and load balancers:
#   resource "tres_server" "web" { ... firewall_id = tres_firewall.web.id }

output "firewall_applied_to" {
  value = tres_firewall.web.server_ids # also: load_balancer_ids
}
