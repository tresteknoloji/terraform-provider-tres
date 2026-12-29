terraform {
  required_providers {
    tres = {
      source = "tresteknoloji/tres"
    }
  }
}

provider "tres" {
  # token = "tres_..."   # or the TRES_TOKEN environment variable (panel > API & Terraform)
  # endpoint = "https://tresteknoloji.com/api/v1"   # default
}

resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

# Optional: put the resources into a project (default: the account's default project).
data "tres_project" "app" {
  default = true # or: name = "Web" / uuid = "…" (from the panel URL) / id = 12
}

resource "tres_server" "web" {
  count       = 2
  name        = "web-0${count.index + 1}"
  location    = "tr-ist-1"     # region name/slug (GET /api/v1/locations)
  image       = "ubuntu-24.04" # OS slug (GET /api/v1/images)
  server_type = "TRS-1"        # plan name (GET /api/v1/server-types)
  ssh_keys    = [tres_ssh_key.default.id]
  ipv4        = true
  ipv6        = true # IPv6 is off unless set (the panel turns it on by default)
  project_id  = data.tres_project.app.id
  firewall_id = tres_firewall.web.id # changed in place; "" removes it; left out = not managed

  # Cloud-init (optional, Linux images): runs once at the first boot - changing it recreates the servers.
  user_data = <<-EOT
    #cloud-config
    packages: [nginx]
  EOT
}

# A custom size instead of a plan (vcpu + ram_gb + disk_gb) - resized in place, disk grows only.
resource "tres_server" "db" {
  name       = "db-01"
  location   = "tr-ist-1"
  image      = "ubuntu-24.04"
  vcpu       = 4
  ram_gb     = 16
  disk_gb    = 100
  ipv6       = true
  ssh_keys   = [tres_ssh_key.default.id]
  project_id = data.tres_project.app.id
}

# An extra disk for the database server.
resource "tres_volume" "pgdata" {
  name    = "pgdata"
  size_gb = 200
  region  = "tr-ist-1"
}

resource "tres_volume_attachment" "pgdata" {
  volume_id = tres_volume.pgdata.id
  server_id = tres_server.db.id
}

# --- Load balancer in front of the web servers ---
resource "tres_load_balancer" "web" {
  name               = "web"
  load_balancer_type = "LB-1"
  location           = "tr-ist-1"
  # firewall_id      = tres_firewall.office.id # optional: who may reach the listener ports
}

resource "tres_load_balancer_listener" "http" {
  load_balancer_id = tres_load_balancer.web.id
  protocol         = "http"
  port             = 80
}

resource "tres_load_balancer_target" "web" {
  count            = length(tres_server.web)
  load_balancer_id = tres_load_balancer.web.id
  server_id        = tres_server.web[count.index].id
}

resource "tres_floating_ip" "web" {
  server = tres_server.web[0].id
  rdns   = "web-01.example.com"
}

resource "tres_firewall" "web" {
  name = "web"
  rule = [
    { protocol = "tcp", port = "80", source = "0.0.0.0/0" },
    { protocol = "tcp", port = "443" },
    { protocol = "tcp", port = "22", source = "203.0.113.0/24" },
    # Unmatched traffic is allowed - end with a deny-all rule to let through only the rules above.
    { action = "deny", protocol = "any", source = "0.0.0.0/0", priority = 9999 },
  ]
}

resource "tres_network" "internal" {
  name = "internal"
  cidr = "10.20.0.0/16"
}

# Private interfaces: the web servers and the database server talk over 10.20.0.0/16.
resource "tres_network_attachment" "web" {
  count      = length(tres_server.web)
  network_id = tres_network.internal.id
  server_id  = tres_server.web[count.index].id
}

resource "tres_network_attachment" "db" {
  network_id = tres_network.internal.id
  server_id  = tres_server.db.id
  ip         = "10.20.0.5" # optional - a fixed address inside the cidr
}

# Resolve plan_id from engine + version + size (instead of a magic number).
# If version is omitted, the newest is selected.
data "tres_database_plan" "mysql" {
  engine  = "mysql"
  version = "8.4" # optional - omit to select the newest version
  ram_gb  = 4     # size: 1, 4, 8
}

resource "tres_database" "app" {
  plan_id     = data.tres_database_plan.mysql.id # engine + version + compute
  disk_gb     = 20                               # usable disk, GB (grow-only)
  label       = "app-db"
  db_name     = "appdb"
  auto_backup = true # daily automatic backup (billed per GB-month)

  # Access is closed by default - add the sources allowed to connect.
  allowed_ips = [
    "${tres_server.web[0].ipv4_address}/32",
    "203.0.113.0/24",
  ]
}

# --- Object storage (S3-compatible) - control plane via the Tres provider ---
resource "tres_object_storage_key" "app" {
  label = "app"
}

resource "tres_bucket" "assets" {
  name     = "app-assets"
  public   = false
  quota_gb = 50
}

# Manage objects/policies with the standard aws provider (data plane):
#   provider "aws" {
#     access_key                  = tres_object_storage_key.app.access_key
#     secret_key                  = tres_object_storage_key.app.secret_key
#     region                      = tres_object_storage_key.app.region
#     skip_credentials_validation = true
#     skip_requesting_account_id  = true
#     s3_use_path_style           = true
#     endpoints { s3 = tres_object_storage_key.app.endpoint }
#   }

output "server_ips" {
  value = tres_server.web[*].ipv4_address
}

output "server_private_ips" {
  value = tres_network_attachment.web[*].ip
}

output "load_balancer_ip" {
  value = tres_load_balancer.web.ipv4_address
}

output "floating_ip" {
  value = tres_floating_ip.web.address
}

output "database_host" {
  value = tres_database.app.host
}

output "database_uri" {
  value     = tres_database.app.uri
  sensitive = true
}

output "s3_endpoint" {
  value = tres_object_storage_key.app.endpoint
}

output "s3_secret_key" {
  value     = tres_object_storage_key.app.secret_key
  sensitive = true
}
