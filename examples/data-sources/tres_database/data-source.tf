data "tres_database" "app" {
  id = "2c3d4e5f-6a7b-8c9d-0e1f-2a3b4c5d6e7f"
}

output "db_status" {
  value = data.tres_database.app.status
}
