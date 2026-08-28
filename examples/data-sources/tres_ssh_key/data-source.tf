# Reference an SSH key that already exists instead of re-declaring it.
data "tres_ssh_key" "default" {
  id = "42"
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
  ssh_keys    = [data.tres_ssh_key.default.id]
}
