# S3 access key for the object-storage control plane.
resource "tres_object_storage_key" "app" {
  label = "app"
}

# Manage objects/policies with the standard aws provider (data plane):
#   provider "aws" {
#     access_key                  = tres_object_storage_key.app.access_key
#     secret_key                  = tres_object_storage_key.app.secret_key
#     region                      = tres_object_storage_key.app.region
#     skip_credentials_validation = true
#     skip_requesting_account_id  = true
#     s3_use_path_style           = true
#     endpoints { s3 = tres_object_storage_key.app.endpoint }
#   }

output "s3_endpoint" {
  value = tres_object_storage_key.app.endpoint
}

output "s3_secret_key" {
  value     = tres_object_storage_key.app.secret_key
  sensitive = true
}
