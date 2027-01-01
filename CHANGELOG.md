# Changelog

## 0.14.2 (2027-01-01)

### Documentation

- `tres_database` and `tres_database_plan`: managed MongoDB is no longer offered, so it is removed
  from the descriptions and the `engine` values. MariaDB, which was already available, is now listed:
  `mysql`, `mariadb`, `postgres`, `valkey`. No change in behavior; existing configurations and state
  are unaffected.

## 0.14.1 (2026-12-29)

### Documentation

- `tres_server`: the `ipv6` description and the examples now say that IPv6 is off by default
  (`false`) in Terraform and the API, unlike the panel, which creates servers with IPv4 + IPv6. The
  examples set `ipv6 = true`. Changing `ipv6` still recreates a server; to turn it on in a
  configuration that already has servers, `lifecycle { ignore_changes = [ipv6] }` keeps them. No
  change in behavior; existing configurations and state are unaffected.

## 0.14.0 (2026-12-29)

Needs version 1.22.0 of the Tres API for the new resources and arguments. Existing configurations keep
working unchanged: without `target_group_id`, listeners, targets and rules use the load balancer's
default target group, which is what every listener used before.

### New

- **`tres_load_balancer_target_group`:** a set of targets with its own `port` and health check
  (`health_mode` = `inherit`, `tcp`, `http` or `none`; `health_path`, `health_expect`). One load
  balancer can now serve several services: one listener per service port, each with its own servers,
  or several domains on the same port with different backends. All arguments except
  `load_balancer_id` change in place. The default group can be imported to manage its settings; it is
  never deleted.
- **`tres_load_balancer_rule`:** sends the traffic for a domain (`host`, exact or `*.example.com`)
  and / or a path prefix (`path`) on a listener to another target group. On `http` and `https`
  listeners it matches the `Host` header and the path, and every certificate of the load balancer is
  offered by SNI; on `tcp` listeners it matches the TLS SNI name and the traffic passes through
  encrypted. Rules are checked in `priority` order. Everything except `listener_id` changes in place.
- `target_group_id` on `tres_load_balancer_listener` (in place) and `tres_load_balancer_target`;
  `listener_id` on `tres_load_balancer_listener` (for rules); `default_target_group_id` on
  `tres_load_balancer`.
- Data sources: `tres_load_balancer` lists `target_groups`, `rules`, `default_target_group_id` and
  the `target_group_id` of listeners and targets; `tres_load_balancer_type` reports `max_rules` and
  `max_certificates`.

### Improved

- **Listeners change in place:** `target_port`, `redirect_https` and `sticky` no longer replace the
  listener, so traffic on its port does not pause. Changing the protocol, the port or the certificate
  still replaces it.
- Clear messages for the new API answers: a target already in the group on the same port, a group
  name that is taken, a group that is still in use, a path on a `tcp` listener, a duplicate rule and
  the plan's rule limit.
- The plan's target limit (`max_targets`) now counts distinct servers and IP addresses: the same
  server in several groups or on several ports counts once.
- With version 1.22.0 of the Tres API, a load balancer created with `firewall_id` and no listeners
  becomes `active` within minutes; before, `apply` could wait until its timeout.

### Fixed

- **`tres_firewall`:** a rule without `priority` was sent with priority 0, which the API rejects
  (`rules.0.priority` must be at least 1), so a firewall like the one in the documentation could not
  be created. The priority of such rules is now left to the API: 10, 20, 30, … by position.

### Notes

- Removing a target group and pointing its listeners or rules elsewhere in the same apply needs
  `lifecycle { create_before_destroy = true }` on the group (Terraform deletes a removed object before
  it updates the objects that referred to it); otherwise apply in two steps. The error message says
  so.
- A rule's `host` must be written in lower case without a trailing dot, the form the API stores;
  other spellings are rejected at plan time with the corrected value.

## 0.13.0 (2026-12-26)

Works best with version 1.18.0 of the Tres API. With older API versions nothing changes.

### Improved

- **`tres_network_attachment` waits until the private interface is ready:** from API 1.18.0 on, the
  attach request answers `status = "attaching"` while the platform sets up the server's private
  network interface in the background. Creating the resource now waits (up to 10 minutes) until the
  status is `attached`, so resources and provisioners that use the private address find it working.
  Before, `apply` could finish while the interface was still being set up.
- If the interface cannot be set up (`status = "error"`), `apply` fails with a clear message and the
  attachment is kept in the state as tainted: the next `apply` detaches it and attaches it again.
- The `status` attribute now reports `attaching`, `attached` or `error`.

## 0.12.1 (2026-12-26)

### Documentation

- Punctuation cleanup across the provider documentation, examples, schema descriptions and
  messages. No change in behavior; existing configurations and state are unaffected.

## 0.12.0 (2026-12-26)

Works best with version 1.17.0 of the Tres API, which sends the answers below.

### Improved

- **Busy volumes and networks are retried:** while a volume is being attached, detached or resized,
  or a private network attachment is being added or removed, the API answers HTTP 409 `volume_busy`
  or `network_busy` instead of failing with a generic error. The request was not applied, so the
  provider waits for the `Retry-After` delay the API sends (5 seconds by default) and sends it again,
  for up to 10 minutes per request or until the resource's timeout ends. Typical case: destroying and
  recreating a `tres_network_attachment` (for example after changing `ip`) while the previous
  detach is still running, or attaching a volume right after resizing it. Other 409 answers (such
  as `already_attached`) are not retried.

## 0.11.0 (2026-12-25)

Needs version 1.15.0 of the Tres API.

### New

- **IP source on servers:** `ip_source` on `tres_server` - where a new server's IP addresses come
  from: `byoip` (the default, the same as leaving it out: your own IP block (BYOIP) first, not
  billed; the Tres pool, billed, when you have no block or it is full) or `shared` (always the Tres
  pool, billed - even when you have a BYOIP block). It applies at creation only and the API does not
  return it: it lives in the Terraform state only. Changing a set value recreates the server (with
  new IP addresses); removing it, or adding it to an existing or imported server, is only recorded -
  the server keeps its addresses and a warning says so. Any other value is rejected at plan time.

## 0.10.0 (2026-12-23)

Needs version 1.14.0 of the Tres API.

### New

- **Cloud-init on servers:** `user_data` on `tres_server` - a `#cloud-config` document or a script
  starting with `#!` that runs once, when the server is created (Linux images only, up to 256 KB).
  It is sensitive, and the API neither stores nor returns it: it lives in the Terraform state only.
  Changing a set value recreates the server (line endings and blank space around the text do not
  count); removing it, or adding it to an existing or imported server, is only recorded - a warning
  says that nothing ran. Invalid user data (a tab-indented YAML line, an unsupported format such as
  `#include`, base64-encoded or unrecognised text, more than 256 KB) and user data on an image
  without cloud-init are rejected at plan time, before a replacement could destroy the current server.

## 0.9.0 (2026-12-23)

Needs version 1.13.0 of the Tres API.

### New

- **`tres_network_attachment`:** attach servers to private networks (`tres_network`) with Terraform -
  an automatic private address or a fixed `ip` inside the network's range. A new server is attached
  as soon as it has finished provisioning; destroy detaches it. Import as
  `<network_id>/<server_id>`. An attachment made outside Terraform (e.g. in the panel) is adopted
  instead of failing.
- **Firewalls on servers:** `firewall_id` on `tres_server` - a `tres_firewall` ID applies that
  firewall (right after the server is created, or in place later - the server is never recreated);
  `""` removes the firewall. Left out, Terraform does not manage the firewall: one assigned in the
  panel stays as it is and is only reported (`""` = none), so upgrading changes nothing.
- **Firewalls on load balancers:** `firewall_id` on `tres_load_balancer` decides who may reach the
  listener ports - set, removed (`""`) and left out the same way as on a server. Only the listener
  ports are ever open; without a firewall they are open to everyone; with one, its rules apply to the
  listener ports only and unmatched traffic is denied.
- New computed attributes: `networks` on `tres_server` (network, private IP, status), `servers` on
  `tres_network`, `server_ids` and `load_balancer_ids` on `tres_firewall` (where it is applied) -
  also on the matching data sources, together with `firewall_id` on `data.tres_server` and
  `data.tres_load_balancer`.

### Changed

- `tres_load_balancer.name` is updated in place (it used to force a new load balancer, with a new IP
  address).
- `tres_firewall` and the examples no longer say to assign firewalls in the panel.
- A `tres_network` that still has servers attached is not deleted (the API answers
  `409 network_in_use`); the error says to detach them first - with `tres_network_attachment`,
  Terraform detaches them before it deletes the network.

### Fixed

- `tres_firewall`: rules listed in another order than their priorities no longer fail with
  "Provider produced inconsistent result after apply" (the API returns them sorted by priority); the
  configured order is kept as long as the rules are the same. A firewall without a `rule` argument no
  longer fails the same way.

## 0.8.0 (2026-12-23)

### New

- **Load balancers:** `tres_load_balancer`, `tres_load_balancer_listener` (`tcp` / `http` / `https`,
  HTTP → HTTPS redirect, cookie stickiness), `tres_load_balancer_target` (your servers or IP
  addresses, port and weight) and `tres_load_balancer_certificate` (TLS for `https` listeners).
  Data sources `tres_load_balancer` (with its listeners, targets and certificates) and
  `tres_load_balancer_type`. Load balancers are created without the default listener - listeners
  and targets are managed only by their own resources.
- **`tres_volume_attachment`:** attach, detach and move block volumes with Terraform. Waits until a new
  volume is available and a new server is running; destroy detaches and waits until the volume is
  free, so the server can be deleted in the same run.
- **Projects:** `tres_project` data source (by `name`, `uuid`, `id` or `default = true`); `project_id`
  on `tres_server` and `tres_network` (and the new `tres_load_balancer`).
- **Custom server sizes:** `tres_server` takes `vcpu` + `ram_gb` + `disk_gb` instead of
  `server_type`. Plans and custom sizes are resized in place, also from one to the other. A disk that
  would shrink is rejected at plan time.
- **Automatic backups on `tres_server`:** `backup_auto`, `backup_frequency` (`daily` / `weekly`) and
  `backup_retention` (newest 1-365 kept). The settings are taken from the configuration; an import or
  the first refresh after upgrading reads the current schedule. **Upgrade note:** if automatic
  backups were switched on in the panel, set `backup_auto = true` (and the frequency / retention you
  use) in the configuration - otherwise the first plan shows `backup_auto = true -> false`.

### Changed

- API errors are typed. A resource is removed from the state only when the API answers 404 - any
  other error (500, 403, a timeout …) fails the refresh instead of silently forgetting a live, billed
  object. Deleting an object that is already gone succeeds.
- HTTP 429 is retried after `Retry-After` (capped at 60 s); reads and other idempotent requests are
  also retried after 502 / 503 / 504 and network errors. Creates are never repeated after a server
  error. `server_suspended` (403) is reported as is, without retrying.
- `project_id` on `tres_volume`, `tres_database` and `tres_kubernetes` is now optional + computed,
  like on the resources that gained it: without it the default project is used and reported;
  removing it from the configuration keeps the resource; changing a configured value forces a new
  resource (resources cannot move between projects).
- `server_type` is read back from the API: imports fill it, plan changes made in the panel show up
  as drift. Moving to another plan always goes through the plan (its price and traffic quota).
- After `terraform import`, arguments the API does not return (image slug, password, SSH keys, the
  IP flags, locations, certificate PEMs, Kubernetes worker settings) are adopted from the
  configuration on the next apply instead of forcing a new resource.
- A `location` spelled differently (`tr-ist-1` ↔ `İstanbul`) no longer replaces servers or load
  balancers; moving to another region still does.
- User-Agent `terraform-provider-tres/<version>`.

### Fixed

- Scaling a `tres_kubernetes` worker pool replaced the whole cluster when `name`, `version` or `ha`
  were not set in the configuration.
- Resizing an unnamed `tres_volume`, or a `tres_database` without `db_name` / `db_user` in the
  configuration, forced a new volume / database.
- `tres_firewall`: `icmp` / `any` rules without a port failed with "inconsistent result after apply";
  rule values are now validated (action, protocol, port required for `tcp` / `udp`, priority
  1-9999). The documentation used a `rule { … }` block syntax that the provider does not accept -
  the examples now use `rule = [ { … } ]`, and note that unmatched traffic is allowed unless the
  list ends with a deny-all rule.
