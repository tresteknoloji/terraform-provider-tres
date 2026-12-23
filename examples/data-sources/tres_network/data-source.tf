data "tres_network" "internal" {
  id = "1b2c3d4e-5f60-7a8b-9c0d-1e2f3a4b5c6d"
}

# The attached servers and their private addresses.
output "private_ips" {
  value = { for s in data.tres_network.internal.servers : s.name => s.ip }
}
