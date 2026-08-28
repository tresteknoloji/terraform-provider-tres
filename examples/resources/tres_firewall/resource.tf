resource "tres_firewall" "web" {
  name = "web"

  rule {
    protocol = "tcp"
    port     = "80"
    source   = "0.0.0.0/0"
  }
  rule {
    protocol = "tcp"
    port     = "443" # source defaults to 0.0.0.0/0
  }
  rule {
    protocol = "tcp"
    port     = "22"
    source   = "203.0.113.0/24" # SSH from the office range only
  }
}
