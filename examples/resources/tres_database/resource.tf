# Resolve engine + version + size to a plan_id (instead of a magic number).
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
  auto_backup = true # daily backup (billed per GB-month)

  # Access is closed by default — list the sources allowed to connect.
  allowed_ips = [
    "203.0.113.0/24",
  ]
}

output "database_host" {
  value = tres_database.app.host
}

output "database_uri" {
  value     = tres_database.app.uri
  sensitive = true
}
