resource "tres_network" "internal" {
  name = "internal"
  cidr = "10.20.0.0/16"
}

# Adds a network interface to the server with a private address in 10.20.0.0/16. Destroying the
# attachment detaches the server. One attachment per server and network.
resource "tres_network_attachment" "web" {
  network_id = tres_network.internal.id
  server_id  = tres_server.web.id
}

# A fixed private address (inside the network's cidr) instead of an automatic one.
resource "tres_network_attachment" "db" {
  network_id = tres_network.internal.id
  server_id  = tres_server.db.id
  ip         = "10.20.0.5"
}

output "web_private_ip" {
  value = tres_network_attachment.web.ip
}
