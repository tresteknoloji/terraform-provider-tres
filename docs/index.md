---
page_title: "Tres Cloud Provider"
description: |-
  Manage Tres Cloud infrastructure - cloud servers, block storage, load balancers, networking, managed databases, Kubernetes and S3-compatible object storage - as code with Terraform.
---

# Tres Cloud Provider

The Tres provider manages [Tres Cloud](https://tresteknoloji.com) infrastructure through the
Tres REST API (`/api/v1`, Bearer token). Declare cloud servers, block volumes, load balancers,
floating IPs, firewalls, private networks, snapshots, managed databases, managed Kubernetes and
S3-compatible object storage as code.

## Example Usage

```terraform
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
```

## Authentication

Generate a `tres_...` token in the panel under **API & Terraform**. Supply it either in the
provider block or - preferably - through the `TRES_TOKEN` environment variable so the secret
never lands in your configuration:

```hcl
provider "tres" {
  token = "tres_..."
}
```

```shell
export TRES_TOKEN="tres_..."
```

The API endpoint defaults to `https://tresteknoloji.com/api/v1`; override it with the
`endpoint` argument or the `TRES_ENDPOINT` variable only if you are told to.

## Projects

Servers, volumes, networks, load balancers, databases and Kubernetes clusters belong to a project of
your account. Without `project_id` they are created in the account's default project; the project
actually used is always reported back in `project_id`.
Look a project up by name, by the uuid shown in the panel, or take the default one:

```hcl
data "tres_project" "web" {
  name = "Web" # or: uuid = "…" / id = 12 / default = true
}

resource "tres_server" "web" {
  # …
  project_id = data.tres_project.web.id
}
```

Resources cannot move between projects: changing a configured `project_id` creates a new resource.
Removing `project_id` from the configuration keeps the resource where it is.

## In-place updates vs. replacement

Some changes are applied **in place** (no new resource, no new IP address); others destroy and
recreate the resource. `terraform plan` always tells you which: in place (`~`) or replace (`-/+`).

| Resource / argument | Change behavior |
|---|---|
| `tres_server.name` | In place - renames the server |
| `tres_server.firewall_id` | In place - a firewall ID applies it, `""` removes it; left out, the firewall is not managed (one assigned in the panel stays) |
| `tres_server.server_type`, or the custom size `vcpu` / `ram_gb` / `disk_gb` | In place - resizes the server; the disk only grows (a smaller disk is rejected at plan time) |
| `tres_server.location`, `image`, `ssh_keys`, `password`, `ipv4` | Forces a new server |
| `tres_server.ipv6` | Forces a new server - IPv6 is off unless `ipv6 = true` (the panel turns it on by default); to turn it on in a configuration that already has servers, `lifecycle { ignore_changes = [ipv6] }` keeps them (without IPv6) |
| `tres_server.user_data` | Forces a new server - cloud-init runs only at creation; removing it, or adding it to an existing or imported server, is only recorded |
| `tres_server.ip_source` | Forces a new server - the IP source applies only at creation; removing it, or adding it to an existing or imported server, is only recorded |
| `tres_volume.size_gb` | In place - grows only |
| `tres_volume_attachment.server_id` / `volume_id` | Moves the volume - detach + attach |
| `tres_network_attachment` (any argument) | Detach + attach again (with the new address) |
| `tres_database` size, backups and `allowed_ips` · `tres_kubernetes` worker count and autoscaling | In place |
| `tres_firewall` rules · `tres_floating_ip` server and `rdns` | In place |
| `tres_load_balancer.name` / `firewall_id` | In place (`firewall_id` as on a server) |
| `tres_load_balancer.load_balancer_type`, `location` (another region), `algorithm` | Forces a new load balancer, with a new IP address |
| `tres_load_balancer_listener.target_group_id` / `target_port` / `redirect_https` / `sticky` | In place |
| `tres_load_balancer_target_group` (all but `load_balancer_id`) · `tres_load_balancer_rule.target_group_id` / `host` / `path` / `priority` | In place |
| other `tres_load_balancer_listener` arguments · `tres_load_balancer_target` / `_certificate` (any argument) | Forces a new listener / target / certificate on the same load balancer |
| `project_id` (when configured) | Forces a new resource |
| `location` spelled differently (slug ↔ name, e.g. `tr-ist-1` ↔ `İstanbul`) on a server or load balancer | No change - the same region |

## Importing existing infrastructure

Every resource can be adopted into Terraform state - with `terraform import` or an `import` block -
and most have a matching **data source** (`data.tres_server`, `data.tres_load_balancer`, …) to read
an object's attributes first. Arguments the API does not return (an image slug, a password, SSH
keys, cloud-init `user_data`, the IP source `ip_source`, certificate PEMs) are taken from your
configuration on the first apply after the import, without recreating the resource. Sub-resources
of a load balancer are imported as `<load_balancer_id>/<listener_id | target_id | certificate_id | target_group_id | rule_id>`;
a volume attachment as `<volume_id>/<server_id>`, a network attachment as `<network_id>/<server_id>`.
See the import example on each resource's page.

## Errors and retries

The API is rate limited. Requests answered with HTTP 429 are retried automatically after the
`Retry-After` delay the API sends; reads are also retried after temporary gateway errors
(502/503/504). A volume or a private network attachment that is in the middle of another operation
(being attached, detached or resized) answers HTTP 409 `volume_busy` or `network_busy`: the request
was not applied, so it is sent again after the `Retry-After` delay, for up to 10 minutes. A resource
that was deleted outside Terraform (HTTP 404) is planned again; any
other error fails the run with the API's message instead of silently dropping the resource from the
state. A server suspended by Tres can still be read, but every change is refused
(`server_suspended`) until it is reinstated - contact support.

## Resources & data sources

| Type | Name | Purpose |
|---|---|---|
| resource | `tres_server` | Cloud server - a plan or a custom size; in-place rename / resize |
| resource | `tres_volume` | Block volume - independent disk (`size_gb` grows in place) |
| resource | `tres_volume_attachment` | Attaches a volume to a server (hot-plug) |
| resource | `tres_load_balancer` | Managed load balancer (IPv4 + IPv6, flat price; optional firewall for the listener ports) |
| resource | `tres_load_balancer_listener` | Port + protocol (`tcp` / `http` / `https`) of a load balancer, sending its traffic to a target group |
| resource | `tres_load_balancer_target` | Backend of a load balancer - a server or an IP address, in a target group |
| resource | `tres_load_balancer_certificate` | TLS certificate for `https` listeners (all certificates of a load balancer are offered by SNI) |
| resource | `tres_load_balancer_target_group` | Target group - backends with their own port and health check (one listener per service, or several services on one port) |
| resource | `tres_load_balancer_rule` | Sends a domain (HTTP `Host` or TLS SNI) and / or a path prefix on a listener to another target group |
| resource | `tres_ssh_key` | SSH key |
| resource | `tres_floating_ip` | Portable IP (attach with `server`, reverse DNS via `rdns`) |
| resource | `tres_firewall` | Firewall group with a list of `rule` objects - applied with `firewall_id` on servers and load balancers |
| resource | `tres_snapshot` | Server snapshot |
| resource | `tres_network` | Private network (VPC) |
| resource | `tres_network_attachment` | Attaches a server to a private network (automatic or fixed private IP) |
| resource | `tres_database` | Managed database - MySQL / MariaDB / PostgreSQL / Valkey |
| resource | `tres_kubernetes` | Managed Kubernetes cluster |
| resource | `tres_bucket` | S3-compatible object-storage bucket |
| resource | `tres_object_storage_key` | S3 access key (pairs with the standard `aws` provider) |
| data | `tres_server` · `tres_volume` · `tres_load_balancer` · `tres_network` · `tres_firewall` · `tres_floating_ip` · `tres_ssh_key` · `tres_snapshot` · `tres_database` · `tres_kubernetes` | Read an existing resource by ID |
| data | `tres_project` | Look a project up by name, uuid, id or `default = true` |
| data | `tres_server_type` · `tres_load_balancer_type` | Resolve a plan name to its specs & price |
| data | `tres_database_plan` | Resolve engine + version + size to a `plan_id` |

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `endpoint` (String) API endpoint URL. Falls back to `TRES_ENDPOINT`, then to `https://tresteknoloji.com/api/v1`.
- `token` (String, Sensitive) API token (panel › API & Terraform). Falls back to the `TRES_TOKEN` environment variable.
