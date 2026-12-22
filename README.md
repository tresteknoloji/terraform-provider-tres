# Terraform Provider — Tres Cloud

Manage [Tres Cloud](https://tresteknoloji.com) infrastructure with Terraform. Wraps the Tres REST
API (`/api/v1`, Bearer token).

> **Status: built + live-tested.** `go mod tidy && go build` compiles clean; the **full lifecycle**
> is verified against the live Tres API with dev_overrides (`apply` → real server + IP + root
> password, `destroy` → deletes). See below for publishing to the Terraform Registry.

## Resources & data sources
| Type | Name | Description |
|---|---|---|
| resource | `tres_server` | Cloud server — a plan (`server_type`) or a custom size (`vcpu` + `ram_gb` + `disk_gb`). Name and size update **in place**; other fields replace |
| resource | `tres_ssh_key` | SSH key |
| resource | `tres_floating_ip` | Portable IP (attach with `server`, reverse DNS via `rdns`) |
| resource | `tres_firewall` | Firewall group (nested `rule` blocks; create/update/delete) |
| resource | `tres_snapshot` | Server snapshot |
| resource | `tres_network` | Private network (VPC / VXLAN) |
| resource | `tres_database` | Managed database — MySQL / PostgreSQL / Valkey / MongoDB (create/resize/backup/firewall/delete) |
| resource | `tres_bucket` | S3-compatible object-storage bucket (name/public/quota; returns `endpoint`+`region`) |
| resource | `tres_object_storage_key` | S3 access key (`access_key`+`secret_key`+`endpoint`+`region`) |
| resource | `tres_volume` | Block volume — independent disk (`size_gb` grows in place) |
| resource | `tres_volume_attachment` | Attach a volume to a server (waits for a new server/volume; detach on destroy) |
| resource | `tres_load_balancer` | Load balancer — plan (`LB-1`) and region by name; every argument replaces |
| resource | `tres_load_balancer_listener` | Listener: `tcp` / `http` / `https` (certificate), `redirect_https`, `sticky` |
| resource | `tres_load_balancer_target` | Backend: `server_id` or `ip`, optional `port` and `weight` |
| resource | `tres_load_balancer_certificate` | TLS certificate (PEM) for `https` listeners |
| data | `tres_server` · `tres_network` · `tres_firewall` · `tres_floating_ip` · `tres_ssh_key` · `tres_snapshot` · `tres_database` · `tres_volume` · `tres_load_balancer` | Read an existing resource by ID (reference / pre-import inspection) |
| data | `tres_server_type` | Resolve a plan name to its specs & price |
| data | `tres_load_balancer_type` | Resolve a load balancer plan name to its limits & price |
| data | `tres_database_plan` | Resolve engine + version + size (`ram_gb`) to a `plan_id` (for `tres_database`) |

## Authentication
Generate a `tres_...` token in the panel under **API & Terraform**.
```hcl
provider "tres" {
  token = "tres_..."        # or: export TRES_TOKEN=tres_...
  # endpoint = "https://tresteknoloji.com/api/v1"   # default
}
```

## Usage
See [`examples/main.tf`](examples/main.tf):
```hcl
resource "tres_ssh_key" "default" {
  name       = "terraform"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "tres_server" "web" {
  name        = "web-01"
  location    = "tr-ist-1"      # region name/slug — not an id
  image       = "ubuntu-24.04"  # OS slug
  server_type = "TRS-1"         # plan name — not an id
  ssh_keys    = [tres_ssh_key.default.id]
}
```

> **By name, not id.** `location`, `image`, and `server_type` always take a human-readable value —
> the API resolves it. Valid values: `GET /api/v1/locations · /images ·
> /server-types`. The `tres_server_type` data source exists only to read a plan's specs/price — you
> do not need it to create a server.

## In-place updates vs. replacement
Most server attributes are immutable — changing them recreates the server. The name and the size
update **in place**:

| Argument | Change behavior |
|---|---|
| `tres_server.name` | In place — renames the server |
| `tres_server.server_type` | In place — resizes CPU/RAM (disk grows only) |
| `tres_server.vcpu` / `ram_gb` / `disk_gb` | In place — custom size (disk grows only; a decrease fails at plan time) |
| every other `tres_server` argument | Forces replacement |

`terraform plan` always shows whether a change updates in place (`~`) or replaces (`-/+`).

A read only drops a resource from the state when the API answers **404**; a network error, a rate
limit or a 5xx fails the refresh instead (the resource is never planned for re-creation because of a
transient error). `429` responses are retried with backoff (`Retry-After` is honoured).

## Testing
`go test ./...` runs the provider against an in-memory fake of the Tres API with the real Terraform
CLI (no account or token needed; Terraform must be on `PATH`).

## Importing
Every resource supports `terraform import`, and each has a matching data source so you can read an
object's attributes first:
```bash
terraform import tres_server.web <server-uuid>
```

## Local build & try-out
```bash
go mod tidy          # resolve dependencies
go build             # compile
make install         # install a dev build under ~/.terraform.d/plugins
```
Dev override in `~/.terraformrc` (try without the registry):
```hcl
provider_installation {
  dev_overrides { "tresteknoloji/tres" = "/ABSOLUTE/PATH/terraform-provider-tres" }
  direct {}
}
```
Then `terraform plan` / `terraform apply` inside `examples/`.

## Publishing to the Terraform Registry
1. Push this directory to GitHub as **`terraform-provider-tres`** (`github.com/tresteknoloji/terraform-provider-tres`).
2. Generate a GPG key; add the **public** part to the Registry and the fingerprint to a GitHub secret (`GPG_FINGERPRINT`).
3. Generate `docs/`: `make docs` (tfplugindocs).
4. Tag a release: `git tag v0.1.0 && git push --tags` → the GitHub Action (goreleaser) builds a signed release.
5. [registry.terraform.io](https://registry.terraform.io) › Publish › connect the GitHub repo. Then:
   ```hcl
   terraform { required_providers { tres = { source = "tresteknoloji/tres" } } }
   ```

## Object Storage (S3-compatible)
The **control plane** (bucket + access key) lives in this provider: `tres_bucket` and
`tres_object_storage_key`. The key resource returns `access_key` + `secret_key` + `endpoint` +
`region` — feed those to the standard **`aws` provider** for the **data plane** (objects, policies,
lifecycle); the S3 ecosystem is mature, so we don't reimplement it:
```hcl
resource "tres_object_storage_key" "app" {}
resource "tres_bucket" "assets" { name = "app-assets" }

provider "aws" {
  access_key                  = tres_object_storage_key.app.access_key
  secret_key                  = tres_object_storage_key.app.secret_key
  region                      = tres_object_storage_key.app.region
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  s3_use_path_style           = true
  endpoints { s3 = tres_object_storage_key.app.endpoint }
}
```

## Notes
- IDs are `uuid` (brand-safe; the internal id never leaks).
- `tres_server.root_password` is only returned on creation — an SSH key is recommended.
- `tres_database`: `plan_id` sets engine + version + compute — resolve it with
  `data.tres_database_plan` (engine+version+ram_gb) or look it up via `GET /api/v1/database-types`.
  Changing it **resizes** (the engine **and version** must stay the same; data is preserved — a
  version change is rejected by the API). `disk_gb` grows only. `password`/`uri` are **sensitive**
  (keep state encrypted). Access is **closed by default** — add IP/CIDR to `allowed_ips` to connect.
  Changing `db_name`/`db_user` forces replacement.
- `tres_object_storage_key.secret_key` is only returned **on creation** (sensitive; not recoverable
  on import). `tres_bucket` settings (`name`/`public`/`quota_gb`) are fixed at creation (no API
  update endpoint → a change replaces); a non-empty bucket is not deleted unless `force_destroy = true`.
- API schema: `https://tresteknoloji.com/api/v1/openapi.json` · Docs: `https://tresteknoloji.com/api`
