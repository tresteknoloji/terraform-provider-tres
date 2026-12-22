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

  # Automatic off-site backups (optional): daily/weekly, keeping the newest N.
  backup_auto      = true
  backup_frequency = "daily"
  backup_retention = 7
}

# A custom size instead of a plan: set vcpu, ram_gb and disk_gb together.
resource "tres_server" "clickhouse" {
  name     = "ch-01"
  location = "tr-ist-1"
  image    = "debian-13"
  vcpu     = 12
  ram_gb   = 48
  disk_gb  = 600 # grows only
  ssh_keys = [tres_ssh_key.default.id]
}

# `name`, `server_type` and the custom size (vcpu / ram_gb / disk_gb) are updated
# in place (rename / resize) with no replacement; the disk only grows. Every other
# argument forces a new server.

output "web_ipv4" {
  value = tres_server.web.ipv4_address
}
