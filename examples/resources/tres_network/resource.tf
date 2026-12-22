resource "tres_network" "internal" {
  name = "internal"
  cidr = "10.20.0.0/16"

  # project_id = data.tres_project.web.id   # optional — defaults to the account's default project
}
