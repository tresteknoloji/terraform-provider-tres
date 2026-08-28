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

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"     # region name/slug (GET /api/v1/locations)
  image       = "ubuntu-24.04" # OS slug (GET /api/v1/images)
  server_type = "TRS-1"        # plan name (GET /api/v1/server-types)
  ssh_keys    = [tres_ssh_key.default.id]
  ipv4        = true
}

resource "tres_floating_ip" "web" {
  server = tres_server.web.id
  rdns   = "web-01.example.com"
}

resource "tres_firewall" "web" {
  name = "web"
  rule {
    protocol = "tcp"
    port     = "80"
    source   = "0.0.0.0/0"
  }
  rule {
    protocol = "tcp"
    port     = "443"
  }
  rule {
    protocol = "tcp"
    port     = "22"
    source   = "203.0.113.0/24"
  }
}

resource "tres_network" "internal" {
  name = "internal"
  cidr = "10.20.0.0/16"
}

# Resolve plan_id from engine + version + size (instead of a magic number).
# If version is omitted, the newest is selected.
data "tres_database_plan" "mysql" {
  engine  = "mysql"
  version = "8.4" # optional — omit to select the newest version
  ram_gb  = 4     # size: 1, 4, 8
}

resource "tres_database" "app" {
  plan_id     = data.tres_database_plan.mysql.id # engine + version + compute
  disk_gb     = 20                               # usable disk, GB (grow-only)
  label       = "app-db"
  db_name     = "appdb"
  auto_backup = true # daily automatic backup (billed per GB-month)

  # Access is closed by default — add the sources allowed to connect.
  allowed_ips = [
    "${tres_server.web.ipv4_address}/32",
    "203.0.113.0/24",
  ]
}

# --- Object storage (S3-compatible) — control plane via the Tres provider ---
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

output "server_ip" {
  value = tres_server.web.ipv4_address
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
