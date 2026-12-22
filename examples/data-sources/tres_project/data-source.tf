# Look a project up by name, by the uuid shown in the panel URL, by its numeric id, or take the
# account's default project.
data "tres_project" "web" {
  name = "Web"
}

data "tres_project" "default" {
  default = true
}

resource "tres_network" "web" {
  name       = "web"
  cidr       = "10.30.0.0/16"
  project_id = data.tres_project.web.id
}
