resource "tres_bucket" "assets" {
  name     = "app-assets"
  public   = false
  quota_gb = 50
}

output "bucket_endpoint" {
  value = tres_bucket.assets.endpoint
}
