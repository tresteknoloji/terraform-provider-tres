resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

# A portable IP that survives server rebuilds.
resource "tres_floating_ip" "web" {
  server = tres_server.web.id   # omit to keep the IP unattached
  rdns   = "web-01.example.com" # optional reverse DNS (PTR)
}

output "floating_ip" {
  value = tres_floating_ip.web.address
}
