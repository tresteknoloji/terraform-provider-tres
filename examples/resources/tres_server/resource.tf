resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"     # region name/slug  (GET /api/v1/locations)
  image       = "ubuntu-24.04" # OS slug           (GET /api/v1/images)
  server_type = "TRS-1"        # plan name         (GET /api/v1/server-types)
  ssh_keys    = [tres_ssh_key.default.id]
  ipv4        = true
}

# `name` and `server_type` are updated in place (rename / resize) with no
# downtime and no replacement. Every other argument forces a new server.

output "web_ipv4" {
  value = tres_server.web.ipv4_address
}
