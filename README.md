# Terraform Provider - Tres Cloud

Manage [Tres Cloud](https://tresteknoloji.com) infrastructure with Terraform. Wraps the Tres REST
API (`/api/v1`, Bearer token).

> **Status: built + live-tested.** `go mod tidy && go build` compiles clean; the **full lifecycle**
> is verified against the live Tres API with dev_overrides (`apply` → real server + IP + root
> password, `destroy` → deletes). See below for publishing to the Terraform Registry.

## Resources & data sources
| Type | Name | Description |
|---|---|---|
| resource | `tres_server` | Cloud server - a plan (`server_type`) or a custom size (`vcpu` + `ram_gb` + `disk_gb`). Name, size and `firewall_id` update **in place**; other fields replace |
| resource | `tres_volume` | Block volume - independent disk (`size_gb` grows in place) |
| resource | `tres_volume_attachment` | Attaches a volume to a server (hot-plug; detach on destroy) |
| resource | `tres_load_balancer` | Managed load balancer (IPv4 + IPv6, flat monthly price; `firewall_id` for the listener ports) |
| resource | `tres_load_balancer_listener` | Listener - `tcp` / `http` / `https` port of a load balancer, sending its traffic to a target group |
| resource | `tres_load_balancer_target` | Target - one of your servers or an IP address, in a target group |
| resource | `tres_load_balancer_certificate` | TLS certificate for `https` listeners (all certificates of a load balancer are offered by SNI) |
| resource | `tres_load_balancer_target_group` | Target group - a set of targets with its own port and health check (one listener per service, or several services on one port) |
| resource | `tres_load_balancer_rule` | Rule - sends a domain (HTTP `Host` or TLS SNI) and / or a path prefix on a listener to another target group |
| resource | `tres_ssh_key` | SSH key |
| resource | `tres_floating_ip` | Portable IP (attach with `server`, reverse DNS via `rdns`) |
| resource | `tres_firewall` | Firewall group (`rule` list; applied with `firewall_id` on servers and load balancers) |
| resource | `tres_snapshot` | Server snapshot |
| resource | `tres_network` | Private network (VPC / VXLAN) |
| resource | `tres_network_attachment` | Attaches a server to a private network (private IP - automatic or fixed) |
| resource | `tres_database` | Managed database - MySQL / PostgreSQL / Valkey / MongoDB (create/resize/backup/firewall/delete) |
| resource | `tres_kubernetes` | Managed Kubernetes cluster (scale / autoscale in place, kubeconfig output) |
| resource | `tres_bucket` | S3-compatible object-storage bucket (name/public/quota; returns `endpoint`+`region`) |
| resource | `tres_object_storage_key` | S3 access key (`access_key`+`secret_key`+`endpoint`+`region`) |
| data | `tres_server` · `tres_volume` · `tres_load_balancer` · `tres_network` · `tres_firewall` · `tres_floating_ip` · `tres_ssh_key` · `tres_snapshot` · `tres_database` · `tres_kubernetes` | Read an existing resource by ID (reference / pre-import inspection) |
| data | `tres_project` | Look a project up by name, uuid, id or `default = true` (for `project_id`) |
| data | `tres_server_type` · `tres_load_balancer_type` | Resolve a plan name to its specs & price |
| data | `tres_database_plan` | Resolve engine + version + size (`ram_gb`) to a `plan_id` (for `tres_database`) |

Servers, volumes, networks, load balancers, databases and Kubernetes clusters take an optional
`project_id`; without it the account's default project is used.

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
  location    = "tr-ist-1"      # region name/slug - not an id
  image       = "ubuntu-24.04"  # OS slug
  server_type = "TRS-1"         # plan name - not an id
  ipv6        = true            # IPv6 is off unless set (the panel turns it on by default)
  ssh_keys    = [tres_ssh_key.default.id]
}
```

> **By name, not id.** `location`, `image`, and `server_type` always take a human-readable value -
> the API resolves it. Valid values: `GET /api/v1/locations · /images ·
> /server-types`. The `tres_server_type` data source exists only to read a plan's specs/price - you
> do not need it to create a server.

## In-place updates vs. replacement
| Argument | Change behavior |
|---|---|
| `tres_server.name` | In place - renames the server |
| `tres_server.firewall_id` | In place - a firewall ID applies it, `""` removes it; left out, the firewall is not managed (one assigned in the panel stays) |
| `tres_server.server_type` or `vcpu` / `ram_gb` / `disk_gb` | In place - resizes (the disk only grows; a smaller disk fails at plan time) |
| `tres_server.user_data` | Forces replacement - cloud-init runs only at creation; removing it, or adding it to an existing or imported server, is only recorded |
| `tres_server.ip_source` | Forces replacement - the IP source applies only at creation; removing it, or adding it to an existing or imported server, is only recorded |
| `tres_server.ipv6` | Forces replacement - IPv6 is off unless `ipv6 = true` (the panel turns it on by default); to turn it on in a configuration that already has servers, `lifecycle { ignore_changes = [ipv6] }` keeps them (without IPv6) |
| every other `tres_server` argument | Forces replacement |
| `tres_volume.size_gb` | In place - grows only |
| `tres_load_balancer.name` / `firewall_id` | In place (`firewall_id` as on a server) |
| `tres_load_balancer_listener.target_group_id` / `target_port` / `redirect_https` / `sticky` | In place |
| `tres_load_balancer_target_group` (all but `load_balancer_id`), `tres_load_balancer_rule.target_group_id` / `host` / `path` / `priority` | In place |
| other `tres_load_balancer` arguments, other listener arguments, targets, certificates | A change replaces the object |
| `tres_network_attachment` (any argument) | Detach + attach again |
| a configured `project_id` | Forces replacement (resources cannot move between projects) |

`terraform plan` always shows whether a change updates in place (`~`) or replaces (`-/+`).

## Importing
Every resource supports `terraform import` (or an `import` block); most have a matching data source so
you can read an object's attributes first. Arguments the API does not return (image slug, password,
SSH keys, cloud-init `user_data`, the IP source `ip_source`, certificate PEMs) are adopted from the
configuration on the next apply - no replacement:
```bash
terraform import tres_server.web <server-uuid>
terraform import tres_load_balancer_listener.https <load-balancer-uuid>/<listener-id>
terraform import tres_volume_attachment.data <volume-uuid>/<server-uuid>
terraform import tres_network_attachment.web <network-uuid>/<server-uuid>
```

## Tests
```bash
go test ./...        # unit tests + resource tests against an in-memory fake of the API
```
The resource tests (terraform-plugin-testing) need only a `terraform` binary on `PATH` - no account,
token or network access.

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
`region` - feed those to the standard **`aws` provider** for the **data plane** (objects, policies,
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
- `tres_server.root_password` is only returned on creation - an SSH key is recommended.
- `tres_server.user_data`: cloud-init run once at the first boot - a `#cloud-config` document or a
  `#!` script, up to 256 KB, Linux images only (`supports_user_data` in `GET /api/v1/images`). It is
  **sensitive** and never returned by the API (kept in the state only). Changing it recreates the
  server; `lifecycle { ignore_changes = [user_data] }` keeps the server instead.
- `tres_server.ip_source`: where a new server's IP addresses come from - `byoip` (the default: your
  own IP block (BYOIP, requested in the panel) first, not billed; the Tres pool, billed, when you have
  no block or it is full) or `shared` (always the Tres pool, billed). It applies at creation only and
  is never returned by the API (kept in the state only); the addresses the server got are in
  `ipv4_address` / `ipv6_address`. Changing it recreates the server.
- `tres_firewall`: apply it with `firewall_id` on `tres_server` / `tres_load_balancer` (`""` removes
  the firewall; left out, Terraform does not manage it and a firewall assigned in the panel stays -
  `firewall_id` then only reports it, `""` = none); `server_ids` and `load_balancer_ids` show where it
  is applied. On a server, traffic that matches no rule is
  **allowed** - end the `rule` list with
  `{ action = "deny", protocol = "any", source = "0.0.0.0/0", priority = 9999 }` to let through only
  what you allow. On a load balancer only the listener ports are ever open: without a firewall they
  are open to everyone; with one, its rules apply to the listener ports only and unmatched traffic is
  denied.
- `tres_network_attachment`: one per server and network; `ip` is optional (an automatic private
  address otherwise). `tres_server.networks` and `tres_network.servers` list the attachments.
- `tres_load_balancer`: listeners, targets and certificates are separate resources; the load balancer
  is created without the default listener. A certificate in use by an `https` listener cannot be
  deleted - Terraform removes the listener first.
- Target groups and rules (Tres API 1.22.0): every load balancer has a default target group
  (`default_target_group_id`); listeners, targets and rules without `target_group_id` use it, so
  configurations written for older versions keep working unchanged. Give each service its own
  `tres_load_balancer_target_group` (with `port` when the service listens on another port than the
  listener) and point listeners (`target_group_id`) and rules (`tres_load_balancer_rule`, by domain or
  path) at it. The plan's target limit counts distinct servers and IP addresses. Add
  `lifecycle { create_before_destroy = true }` to target groups so that removing a group and pointing
  its listeners or rules elsewhere works in one apply.
- Rate limits: HTTP 429 is retried after `Retry-After`. A server suspended by Tres is readable, but
  changes are refused with `server_suspended` (contact support).
- Busy resources: HTTP 409 `volume_busy` / `network_busy` (a volume or a private network attachment
  is in the middle of another operation; the request was not applied) is retried after
  `Retry-After`, for up to 10 minutes per request.
- `tres_database`: `plan_id` sets engine + version + compute - resolve it with
  `data.tres_database_plan` (engine+version+ram_gb) or look it up via `GET /api/v1/database-types`.
  Changing it **resizes** (the engine **and version** must stay the same; data is preserved - a
  version change is rejected by the API). `disk_gb` grows only. `password`/`uri` are **sensitive**
  (keep state encrypted). Access is **closed by default** - add IP/CIDR to `allowed_ips` to connect.
  Changing `db_name`/`db_user` forces replacement.
- `tres_object_storage_key.secret_key` is only returned **on creation** (sensitive; not recoverable
  on import). `tres_bucket` settings (`name`/`public`/`quota_gb`) are fixed at creation (no API
  update endpoint → a change replaces); a non-empty bucket is not deleted unless `force_destroy = true`.
- API schema: `https://tresteknoloji.com/api/v1/openapi.json` · Docs: `https://tresteknoloji.com/api`
