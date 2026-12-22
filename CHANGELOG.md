# Changelog

## 0.8.0 (2026-12-23)

### New

- **Load balancers:** `tres_load_balancer`, `tres_load_balancer_listener` (`tcp` / `http` / `https`,
  HTTP → HTTPS redirect, cookie stickiness), `tres_load_balancer_target` (your servers or IP
  addresses, port and weight) and `tres_load_balancer_certificate` (TLS for `https` listeners).
  Data sources `tres_load_balancer` (with its listeners, targets and certificates) and
  `tres_load_balancer_type`. Load balancers are created without the default listener — listeners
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
  `backup_retention` (newest 1–365 kept). The settings are taken from the configuration; an import or
  the first refresh after upgrading reads the current schedule. **Upgrade note:** if automatic
  backups were switched on in the panel, set `backup_auto = true` (and the frequency / retention you
  use) in the configuration — otherwise the first plan shows `backup_auto = true -> false`.

### Changed

- API errors are typed. A resource is removed from the state only when the API answers 404 — any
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
  1–9999). The documentation used a `rule { … }` block syntax that the provider does not accept —
  the examples now use `rule = [ { … } ]`, and note that unmatched traffic is allowed unless the
  list ends with a deny-all rule.
