resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"
  image       = "ubuntu-24.04"
  server_type = "TRS-1"
}

resource "tres_snapshot" "web_backup" {
  server = tres_server.web.id
  label  = "web-01 before upgrade"
}
