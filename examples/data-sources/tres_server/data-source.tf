# Look up a server that already exists (e.g. created in the panel).
data "tres_server" "web" {
  id = "7b1e2c34-1a2b-4c3d-8e9f-0a1b2c3d4e5f"
}

output "web_ip" {
  value = data.tres_server.web.ipv4_address
}

output "web_private_ips" {
  value = { for n in data.tres_server.web.networks : n.name => n.ip }
}

output "web_firewall" {
  value = data.tres_server.web.firewall_id # null = no firewall
}
