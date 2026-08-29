data "tres_volume" "data" {
  id = "4d5e6f70-1a2b-3c4d-5e6f-7a8b9c0d1e2f"
}

output "device" {
  value = data.tres_volume.data.device
}
