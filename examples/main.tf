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

# Plan_id'yi motor + sürüm + boyuttan çöz (sihirli sayı yerine). version verilmezse en yenisi.
data "tres_database_plan" "mysql" {
  engine  = "mysql"
  version = "8.4"        # opsiyonel — kaldırırsan en yeni sürüm seçilir
  ram_gb  = 4            # boyut: 1, 4, 8
}

resource "tres_database" "app" {
  plan_id     = data.tres_database_plan.mysql.id   # motor + sürüm + compute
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

# --- Nesne depolama (S3-uyumlu) — kontrol düzlemi Tres provider'ıyla ---
resource "tres_object_storage_key" "app" {
  label = "app"
}

resource "tres_bucket" "assets" {
  name     = "app-assets"
  public   = false
  quota_gb = 50
}

# Nesneleri/policy'leri standart aws provider'ıyla yönetin (veri düzlemi):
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
