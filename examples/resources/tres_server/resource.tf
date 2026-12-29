resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

data "tres_project" "web" {
  name = "Web" # optional - without project_id the account's default project is used
}

resource "tres_firewall" "web" {
  name = "web"
  rule = [
    { protocol = "tcp", port = "443" },
    { protocol = "tcp", port = "22", source = "203.0.113.0/24" },
    { action = "deny", protocol = "any", source = "0.0.0.0/0", priority = 9999 },
  ]
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"     # region name/slug  (GET /api/v1/locations)
  image       = "ubuntu-24.04" # OS slug           (GET /api/v1/images)
  server_type = "TRS-1"        # plan name         (GET /api/v1/server-types)
  ssh_keys    = [tres_ssh_key.default.id]
  ipv4        = true
  ipv6        = true # IPv6 is off unless set (the panel turns it on by default)
  project_id  = data.tres_project.web.id
  firewall_id = tres_firewall.web.id # optional - changed in place; "" removes the firewall

  # Automatic off-site backups (optional): daily/weekly, keeping the newest N.
  backup_auto      = true
  backup_frequency = "daily"
  backup_retention = 7

  # Cloud-init (optional, Linux images): runs once, at the first boot. Changing it recreates the server.
  user_data = <<-EOT
    #cloud-config
    packages:
      - nginx
    runcmd:
      - systemctl enable --now nginx
  EOT

  # IP source (optional): "byoip" (the default) takes the IP addresses from your own IP block (BYOIP)
  # first, "shared" always from the Tres pool. Applies at creation only - changing it recreates the server.
  # ip_source = "shared"
}

# A custom size instead of a plan: set vcpu, ram_gb and disk_gb together (no server_type).
resource "tres_server" "worker" {
  name     = "worker-01"
  location = "tr-ist-1"
  image    = "ubuntu-24.04"
  vcpu     = 4
  ram_gb   = 16
  disk_gb  = 200
  ipv6     = true
  ssh_keys = [tres_ssh_key.default.id]
}

# `name`, `server_type`, the custom size (`vcpu`, `ram_gb`, `disk_gb`) and `firewall_id` are updated
# in place (rename / resize / firewall change) - the server is not recreated. Disks only grow: a
# smaller disk is rejected at plan time. Every other argument forces a new server.
# `ipv4` / `ipv6` choose the server's public addresses at creation. IPv6 is off unless `ipv6 = true` (the
# panel turns it on by default). Changing either recreates the server; to turn IPv6 on in a configuration
# that already has servers, `lifecycle { ignore_changes = [ipv6] }` keeps those servers (without IPv6).
# `user_data` (cloud-init) runs only when the server is created: changing it recreates the server, while
# removing it - or adding it to an existing server - changes nothing on the server. Keep a server when
# its user data changes with `lifecycle { ignore_changes = [user_data] }`. Up to 256 KB: a #cloud-config
# document or a script starting with #! - e.g. user_data = file("cloud-init.yaml").
# `ip_source` decides where a new server's IP addresses come from: "byoip" (the default - your own IP
# block first, not billed; the Tres pool, billed, when you have none or it is full) or "shared" (always
# the Tres pool). Changing it recreates the server; removing it, or adding it to an existing server,
# changes nothing on the server.
# Without `firewall_id`, Terraform does not manage the firewall: one assigned in the panel stays as it
# is (`tres_server.<name>.firewall_id` reports it, "" = none); `firewall_id = ""` removes it.
# Private networks: attach the server with tres_network_attachment.

output "web_ipv4" {
  value = tres_server.web.ipv4_address
}

output "web_ipv6" {
  value = tres_server.web.ipv6_address
}
