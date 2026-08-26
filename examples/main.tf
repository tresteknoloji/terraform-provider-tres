terraform {
  required_providers {
    tres = {
      source = "tresteknoloji/tres"
    }
  }
}

provider "tres" {
  # token = "tres_..."   # ya da TRES_TOKEN ortam değişkeni (panel › API & Terraform)
  # endpoint = "https://tresteknoloji.com/api/v1"   # varsayılan
}

resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"       # bölge adı/slug (GET /api/v1/locations)
  image       = "ubuntu-24.04"   # OS slug (GET /api/v1/images)
  server_type = "TRS-1"          # paket adı (GET /api/v1/server-types)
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

resource "tres_database" "app" {
  plan_id     = 1        # motor + sürüm + compute (GET /api/v1/database-types)
  disk_gb     = 20       # kullanılabilir disk, GB (yalnız büyütülebilir)
  label       = "app-db"
  db_name     = "appdb"
  auto_backup = true     # günlük otomatik yedek (GB-ay ücretli)

  # Erişim varsayılan kapalı — bağlanacak kaynakları buraya ekleyin.
  allowed_ips = [
    "${tres_server.web.ipv4_address}/32",
    "203.0.113.0/24",
  ]
}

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
