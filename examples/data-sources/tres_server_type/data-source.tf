# Resolve a plan name to its specs and price.
data "tres_server_type" "small" {
  name = "TRS-1"
}

output "small_monthly_price" {
  value = data.tres_server_type.small.monthly_price
}
