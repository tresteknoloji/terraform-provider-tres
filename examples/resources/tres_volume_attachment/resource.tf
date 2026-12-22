resource "tres_server" "db" {
  name        = "db-01"
  location    = "tr-ist-1"
  image       = "debian-13"
  server_type = "TRS-6"
}

resource "tres_volume" "data" {
  name    = "db-01-data"
  size_gb = 500
  region  = "tr-ist-1" # same region as the server
}

# Attaches the volume (live). A freshly created server or volume is waited for.
# Destroying this resource detaches the volume and keeps its data.
resource "tres_volume_attachment" "data" {
  volume_id = tres_volume.data.id
  server_id = tres_server.db.id
}

output "device" {
  value = tres_volume_attachment.data.device # e.g. /dev/vdb — mount by UUID/label
}
