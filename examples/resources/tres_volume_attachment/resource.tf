resource "tres_volume" "data" {
  name    = "data"
  size_gb = 100
  region  = "tr-ist-1" # the server's region
}

# Hot-plugs the volume into the server (no reboot). Destroying the attachment detaches the volume —
# the data stays on it. Point server_id at another server to move the volume.
resource "tres_volume_attachment" "data" {
  volume_id = tres_volume.data.id
  server_id = tres_server.db.id
}

output "data_device" {
  value = tres_volume_attachment.data.device # e.g. /dev/vdb — format and mount it inside the server
}
