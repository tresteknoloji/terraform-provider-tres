resource "tres_volume" "data" {
  name    = "data"
  size_gb = 100
  region  = "tr-ist-1" # region name/slug (GET /api/v1/locations)
}

# size_gb grows in place; every other argument forces a new volume.
# Attach the volume to a server from the panel, REST API, or MCP.

output "volume_status" {
  value = tres_volume.data.status
}
