# Resolve engine + version + size to a plan_id for tres_database.
data "tres_database_plan" "mysql" {
  engine  = "mysql"
  version = "8.4" # optional — omit for the newest version
  ram_gb  = 4     # size: 1, 4, 8
}

output "mysql_plan_id" {
  value = data.tres_database_plan.mysql.id
}
