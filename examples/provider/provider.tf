terraform {
  required_providers {
    tres = {
      source = "tresteknoloji/tres"
    }
  }
}

# Generate a token in the panel under "API & Terraform".
# It can also be supplied via the TRES_TOKEN environment variable.
provider "tres" {
  token = "tres_..."
  # endpoint = "https://tresteknoloji.com/api/v1"   # default
}
