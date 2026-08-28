data "tres_floating_ip" "web" {
  id = "9c0f7a12-3b4c-4d5e-9f80-1a2b3c4d5e6f"
}

output "ip" {
  value = data.tres_floating_ip.web.address
}
