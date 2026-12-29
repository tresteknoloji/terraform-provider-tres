package provider

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type serverResource struct{ client *Client }

func NewServerResource() resource.Resource { return &serverResource{} }

type serverModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Location     types.String  `tfsdk:"location"`
	Image        types.String  `tfsdk:"image"`
	ServerType   types.String  `tfsdk:"server_type"`
	SSHKeys      types.List    `tfsdk:"ssh_keys"`
	IPv4         types.Bool    `tfsdk:"ipv4"`
	IPv6         types.Bool    `tfsdk:"ipv6"`
	Password     types.String  `tfsdk:"password"`
	UserData     types.String  `tfsdk:"user_data"` // cloud-init - sent at creation only; the API never returns it
	IPSource     types.String  `tfsdk:"ip_source"` // byoip | shared - sent at creation only; the API never returns it
	ProjectID    types.Int64   `tfsdk:"project_id"`
	FirewallID   types.String  `tfsdk:"firewall_id"`
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	RootPassword types.String  `tfsdk:"root_password"`
	Networks     types.List    `tfsdk:"networks"`
	// Automatic backups - configuration-authoritative (not read back); a change calls backup-schedule.
	BackupAuto      types.Bool   `tfsdk:"backup_auto"`
	BackupFrequency types.String `tfsdk:"backup_frequency"`
	BackupRetention types.Int64  `tfsdk:"backup_retention"`
}

type serverAPI struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Status       string             `json:"status"`
	Region       string             `json:"region"`
	Image        string             `json:"image"`
	VCPU         int64              `json:"vcpu"`
	RAMGb        float64            `json:"ram_gb"`
	DiskGb       int64              `json:"disk_gb"`
	PrimaryIP    string             `json:"primary_ip"`
	IPv6         string             `json:"ipv6"`
	MonthlyPrice float64            `json:"monthly_price"`
	ProjectID    *int64             `json:"project_id"`
	ServerType   *string            `json:"server_type"` // plan name; null = custom size (newer API versions)
	Backup       *serverBackupAPI   `json:"backup"`
	FirewallID   *string            `json:"firewall_id"` // the firewall applied to the server; null = none
	Networks     []serverNetworkAPI `json:"networks"`    // private networks the server is attached to
}

// serverNetworkAPI - a private network the server is attached to (server object).
type serverNetworkAPI struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	IP     string `json:"ip"`
	Status string `json:"status"`
}

var serverNetworkObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"id": types.StringType, "name": types.StringType, "ip": types.StringType, "status": types.StringType,
}}

// serverNetworksValue - the `networks` list of a server (resource and data source).
func serverNetworksValue(nets []serverNetworkAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(nets))
	for _, n := range nets {
		obj, d := types.ObjectValue(serverNetworkObjType.AttrTypes, map[string]attr.Value{
			"id":     types.StringValue(n.ID),
			"name":   types.StringValue(n.Name),
			"ip":     stringOrNull(n.IP),
			"status": types.StringValue(n.Status),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(serverNetworkObjType, items)
	diags.Append(d...)
	return list, diags
}

// serverBackupAPI - the automatic backup schedule (server detail only; null when never configured).
type serverBackupAPI struct {
	Auto      bool   `json:"auto"`
	Frequency string `json:"frequency"`
	Retention int64  `json:"retention"`
}

type serverEnvelope struct {
	Server serverAPI `json:"server"`
}

type serverCreateResp struct {
	Servers       []serverAPI `json:"servers"`
	RootPasswords []string    `json:"root_passwords"`
}

// Custom-size limits - the same bounds the API validates for a custom server.
const (
	customMinVCPU, customMaxVCPU = 1, 64
	customMinRAM, customMaxRAM   = 1, 256
	customMinDisk, customMaxDisk = 20, 1024
)

func (r *serverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	adoptStr := []planmodifier.String{replaceUnlessImportedString{}}
	keepStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		MarkdownDescription: "A **cloud server** (virtual machine). Size it either with a plan (`server_type`) or with a custom size (`vcpu` + `ram_gb` + `disk_gb`). `name`, the plan, the custom size and a configured `firewall_id` are updated **in place** (rename / resize / firewall change - the server is NOT destroyed; the disk only grows). Changing `location`, `image`, `ipv4`, `ipv6`, `ssh_keys`, `password`, a configured `project_id`, a set `user_data` or a set `ip_source` forces the server to be recreated. Run cloud-init at the first boot with `user_data`; choose where the IP addresses come from (your own IP block or the Tres pool) with `ip_source`. Attach the server to private networks with `tres_network_attachment`.",
		Attributes: map[string]schema.Attribute{
			"id":   schema.StringAttribute{Computed: true, MarkdownDescription: "Server ID (uuid).", PlanModifiers: keepStr},
			"name": schema.StringAttribute{Required: true, MarkdownDescription: "Server name (hostname). **Mutable** - a change renames the server in place (no replacement)."},
			"location": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Region name/slug (GET `/locations`). Moving to another region **forces a new server**; another spelling of the same region (slug ↔ name) does not.",
			},
			"image": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Operating-system slug (e.g. `ubuntu-24.04`, GET `/images`). Changing it **forces a new server**.",
				PlanModifiers:       adoptStr,
			},
			"server_type": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Plan name (e.g. `TRS-1`, GET `/server-types` or the `tres_server_type` data source). **Mutable** - a change **resizes** the server in place (a brief migration may occur). Set either `server_type` or a custom size (`vcpu` + `ram_gb` + `disk_gb`), not both. A plan whose disk is smaller than the server's current disk is rejected at plan time (disks cannot shrink).",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"vcpu": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: fmt.Sprintf("Custom size: number of vCPUs (%d-%d). Set together with `ram_gb` and `disk_gb` instead of `server_type`; **mutable** (in-place resize). With `server_type` it is read from the plan.", customMinVCPU, customMaxVCPU),
				Validators:          []validator.Int64{int64validator.Between(customMinVCPU, customMaxVCPU)},
			},
			"ram_gb": schema.Float64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: fmt.Sprintf("Custom size: memory in whole GB (%d-%d). **Mutable** (in-place resize). With `server_type` it is read from the plan.", customMinRAM, customMaxRAM),
				Validators:          []validator.Float64{float64validator.Between(customMinRAM, customMaxRAM), wholeNumberValidator{}},
			},
			"disk_gb": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: fmt.Sprintf("Custom size: disk in GB (%d-%d). **Mutable, grow only** - a value smaller than the current disk is rejected at plan time. With `server_type` it is read from the plan.", customMinDisk, customMaxDisk),
				Validators:          []validator.Int64{int64validator.Between(customMinDisk, customMaxDisk)},
			},
			"ssh_keys": schema.ListAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "SSH key IDs (use `tres_ssh_key.id`). Keys are installed at creation - changing the list **forces a new server**.",
				PlanModifiers:       []planmodifier.List{replaceUnlessImportedList{}},
			},
			"ipv4": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(true),
				MarkdownDescription: "Attach a primary IPv4 address (default `true`). Changing it **forces a new server**.",
				PlanModifiers:       []planmodifier.Bool{replaceUnlessImportedBool{}},
			},
			"ipv6": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Attach an IPv6 address (default `false`). Unlike the panel, which turns IPv6 on by default, Terraform and the API add IPv6 only with `ipv6 = true` - set it for a dual-stack server. " +
					"Changing it **forces a new server**; to turn it on in a configuration that already has servers, `lifecycle { ignore_changes = [ipv6] }` keeps those servers (without IPv6).",
				PlanModifiers: []planmodifier.Bool{replaceUnlessImportedBool{}},
			},
			"password": schema.StringAttribute{
				Optional: true, Sensitive: true,
				MarkdownDescription: "Root password (generated if empty). Changing it **forces a new server**.",
				PlanModifiers:       adoptStr,
			},
			"user_data": schema.StringAttribute{
				Optional: true, Sensitive: true,
				MarkdownDescription: "Cloud-init **user data**, run **once** when the server is created (the first boot): a `#cloud-config` YAML document (the header line is optional) or a script that starts with `#!` (run as root). " +
					"Only Linux images run it (`supports_user_data` in GET `/images`); user data on another image (Windows, FreeBSD, MikroTik, …) is rejected at plan time. " +
					"At most 256 KB of text; YAML is indented with spaces only (a line that starts with a tab is rejected), and other cloud-init formats (`#include`, `#cloud-boothook`, Jinja templates, MIME multipart) are not supported. " +
					"Pass plain text, not base64 (no `base64encode`); without the `#cloud-config` header the first line must be a YAML `key:`. " +
					"Tres does not store it and the API never returns it - it is kept in the Terraform state only (sensitive). " +
					"Changing a set value **forces a new server** (its disk is wiped); line endings and blank space around the text do not count as a change. " +
					"Removing it, or adding it to an existing or imported server, is only recorded - nothing runs on the server (a warning says so). " +
					"To keep a server when its user data changes, add `lifecycle { ignore_changes = [user_data] }`.",
				PlanModifiers: []planmodifier.String{userDataReplace{}},
				Validators:    []validator.String{userDataValidator{}},
			},
			"ip_source": schema.StringAttribute{
				Optional: true,
				MarkdownDescription: "Where the server's IP addresses come from, at creation: `byoip` (the default - the account's own IP block (BYOIP), not billed, first; " +
					"the Tres pool, billed, when the account has no block or the block is full) or `shared` (always the Tres pool, billed - even when the account has a BYOIP block). " +
					"Left out, the default applies. The API does not return it - it is kept in the Terraform state only; the addresses the server got are in `ipv4_address` / `ipv6_address`. " +
					"Changing a set value **forces a new server** (with new IP addresses). " +
					"Removing it, or adding it to an existing or imported server, is only recorded - the server keeps its addresses (a warning says so).",
				PlanModifiers: []planmodifier.String{ipSourceReplace{}},
				Validators:    []validator.String{stringvalidator.OneOf(ipSourceBYOIP, ipSourceShared)},
			},
			"project_id": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: projectIDDescription,
				PlanModifiers:       projectIDModifiers(),
			},
			"firewall_id": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The firewall of the server. Set it to a `tres_firewall` ID (`tres_firewall.<name>.id`) to apply that firewall - right after the server is created, or **in place** later (the server is not recreated). Set it to `\"\"` to remove the firewall (one assigned outside Terraform afterwards then shows up as a change). **Left out**, Terraform does not manage the firewall: whatever is applied - e.g. assigned in the panel - stays as it is and is only reported here (`\"\"` = none); a server Terraform creates (or recreates) then starts without one. On a server, traffic that matches no rule is allowed - see `tres_firewall`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"networks": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Private networks the server is attached to - however they were attached (`tres_network_attachment`, the panel or the API).",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":     schema.StringAttribute{Computed: true, MarkdownDescription: "Network ID (uuid)."},
					"name":   schema.StringAttribute{Computed: true, MarkdownDescription: "Network name."},
					"ip":     schema.StringAttribute{Computed: true, MarkdownDescription: "The server's private IPv4 address in the network."},
					"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Attachment status."},
				}},
			},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Current status (`running`, `provisioning`, `migrating`, …)."},
			"region":        schema.StringAttribute{Computed: true, MarkdownDescription: "Region the server runs in.", PlanModifiers: keepStr},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Primary IPv4 address (empty if `ipv4 = false`).", PlanModifiers: keepStr},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "IPv6 address (empty if `ipv6 = false`).", PlanModifiers: keepStr},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Estimated monthly price."},
			"root_password": schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Only returned on creation (an SSH key is recommended).", PlanModifiers: keepStr},
			"backup_auto": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Enable automatic scheduled off-site backups (default `false`). Kept newest `backup_retention`; the first backup runs immediately.",
			},
			"backup_frequency": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("daily"),
				MarkdownDescription: "Automatic backup frequency: `daily` or `weekly` (default `daily`). Applies when `backup_auto = true`.",
				Validators:          []validator.String{stringvalidator.OneOf("daily", "weekly")},
			},
			"backup_retention": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(7),
				MarkdownDescription: "How many automatic backups to keep - newest N, older pruned (default `7`). Applies when `backup_auto = true`.",
				Validators:          []validator.Int64{int64validator.Between(1, 365)},
			},
		},
	}
}

func (r *serverResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		// Either a plan or a custom size - not both, not neither.
		resourcevalidator.ExactlyOneOf(path.MatchRoot("server_type"), path.MatchRoot("vcpu")),
		resourcevalidator.RequiredTogether(path.MatchRoot("vcpu"), path.MatchRoot("ram_gb"), path.MatchRoot("disk_gb")),
	}
}

func (r *serverResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

// ModifyPlan -
//   - location: another region forces a new server; another spelling of the same region does not;
//   - unchanged plan → the sizes stay as they are (no "(known after apply)" noise on a rename);
//   - a new plan whose specs equal the current ones → the sizes are known at plan time;
//   - a disk that would shrink (custom size or a smaller plan) → error at plan time (the API rejects it);
//   - user_data on an image that does not run cloud-init → error at plan time (see planUserDataImage).
func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() {
		r.planUserDataImage(ctx, plan, true, resp) // create
		return
	}
	var state, cfg serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.modifyUpdatePlan(ctx, req, resp, plan, state, cfg)
	if !resp.Diagnostics.HasError() {
		r.planUserDataImage(ctx, plan, serverMayBeRecreated(plan, state, resp), resp)
	}
}

// serverMayBeRecreated - whether the planned change may create the server again (and so run its
// user_data): a replacement found so far, or a change of an argument that forces one. It errs on the side
// of yes - a false positive only costs one GET /images.
func serverMayBeRecreated(plan, state serverModel, resp *resource.ModifyPlanResponse) bool {
	return len(resp.RequiresReplace) > 0 || userDataReplaces(state.UserData, plan.UserData) || ipSourceReplaces(state.IPSource, plan.IPSource) ||
		!plan.Image.Equal(state.Image) || !plan.SSHKeys.Equal(state.SSHKeys) ||
		!plan.IPv4.Equal(state.IPv4) || !plan.IPv6.Equal(state.IPv6) ||
		!plan.Password.Equal(state.Password) || !plan.ProjectID.Equal(state.ProjectID)
}

// planUserDataImage - user_data on an image that does not run cloud-init (Windows, FreeBSD, MikroTik, …) is
// rejected at plan time when the server is going to be created: otherwise a replacement would destroy the
// current server before the API refuses to create the new one. Best effort - without the image list, or
// with an API that does not report supports_user_data, the API decides when the server is created.
func (r *serverResource) planUserDataImage(ctx context.Context, plan serverModel, created bool, resp *resource.ModifyPlanResponse) {
	if !created || r.client == nil || !userDataSet(plan.UserData) || !known(plan.Image) {
		return
	}
	if supported, found := imageSupportsUserData(ctx, r.client, plan.Image.ValueString()); found && !supported {
		resp.Diagnostics.AddAttributeError(path.Root("user_data"), "user_data is not supported on this image",
			fmt.Sprintf("Image %q does not run cloud-init user data - only Linux images do (supports_user_data in GET /images). Remove user_data or choose a Linux image.", plan.Image.ValueString()))
	}
}

// modifyUpdatePlan - ModifyPlan for an existing server (location, sizes, disk shrink).
func (r *serverResource) modifyUpdatePlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, plan, state, cfg serverModel) {
	planLocationReplace(ctx, r.client, "location", plan.Location, state.Location, state.Region, req.Private, resp)

	if cfg.ServerType.IsNull() {
		// Custom size: the values come from configuration.
		if known(plan.DiskGb) && known(state.DiskGb) && plan.DiskGb.ValueInt64() < state.DiskGb.ValueInt64() {
			resp.Diagnostics.AddAttributeError(path.Root("disk_gb"), "Disk cannot shrink",
				fmt.Sprintf("The server's disk is %d GB; disk_gb can only grow (requested %d GB).", state.DiskGb.ValueInt64(), plan.DiskGb.ValueInt64()))
		}
		return
	}
	if plan.ServerType.IsUnknown() {
		return
	}

	keepSizes := func() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("vcpu"), state.VCPU)...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("ram_gb"), state.RAMGb)...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("disk_gb"), state.DiskGb)...)
	}

	if known(state.ServerType) && sameServerType(ctx, r.client, plan.ServerType.ValueString(), state.ServerType.ValueString()) {
		keepSizes()
		return
	}

	// A different plan. Look it up (best effort - without the catalog the sizes are simply unknown).
	if r.client == nil {
		return
	}
	st, found, err := lookupServerType(ctx, r.client, plan.ServerType.ValueString())
	if err != nil {
		return
	}
	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("server_type"), "Unknown server type",
			fmt.Sprintf("There is no plan named %q (GET /server-types or the tres_server_type data source).", plan.ServerType.ValueString()))
		return
	}
	if known(state.DiskGb) && st.DiskGb < state.DiskGb.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("server_type"), "Disk cannot shrink",
			fmt.Sprintf("Plan %s has a %d GB disk, the server already has %d GB - disks cannot shrink. Pick a plan with at least %d GB of disk, or use a custom size (vcpu, ram_gb, disk_gb) to change only CPU/RAM.",
				st.Name, st.DiskGb, state.DiskGb.ValueInt64(), state.DiskGb.ValueInt64()))
		return
	}
	if sameSize(st.VCPU, st.RAMGb, st.DiskGb, state) {
		keepSizes()
	}
}

func (r *serverResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{
		"name":     plan.Name.ValueString(),
		"location": plan.Location.ValueString(),
		"image":    plan.Image.ValueString(),
		"ipv4":     plan.IPv4.ValueBool(),
		"ipv6":     plan.IPv6.ValueBool(),
		"count":    1,
	}
	if known(plan.ServerType) {
		body["server_type"] = plan.ServerType.ValueString()
	} else {
		body["cpu"] = plan.VCPU.ValueInt64()
		body["ram_gb"] = int64(plan.RAMGb.ValueFloat64())
		body["disk_gb"] = plan.DiskGb.ValueInt64()
	}
	if known(plan.Password) && plan.Password.ValueString() != "" {
		body["password"] = plan.Password.ValueString()
	}
	if userDataSet(plan.UserData) { // blank = none
		body["user_data"] = plan.UserData.ValueString()
	}
	if ipSourceSet(plan.IPSource) { // left out = the API's default (byoip)
		body["ip_source"] = plan.IPSource.ValueString()
	}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}
	if known(plan.FirewallID) && plan.FirewallID.ValueString() != "" { // "" = no firewall
		body["firewall_id"] = plan.FirewallID.ValueString()
	}
	if known(plan.SSHKeys) {
		ids, err := sshKeyIDs(ctx, plan.SSHKeys)
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("ssh_keys"), "Invalid SSH key ID", err.Error())
			return
		}
		body["ssh_keys"] = ids
	}

	var out serverCreateResp
	if err := r.client.Post(ctx, "/servers", body, &out); err != nil {
		resp.Diagnostics.AddError("Server could not be created", err.Error())
		return
	}
	if len(out.Servers) == 0 {
		resp.Diagnostics.AddError("Unexpected API response", "The API did not return the created server.")
		return
	}
	resp.Diagnostics.Append(r.apply(&plan, out.Servers[0])...)
	if len(out.RootPasswords) > 0 && out.RootPasswords[0] != "" {
		plan.RootPassword = types.StringValue(out.RootPasswords[0])
	} else {
		plan.RootPassword = types.StringNull()
	}

	// Track the server before anything else can fail, so an error below does not orphan it.
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Automatic backups are a separate action (not part of the create body).
	if plan.BackupAuto.ValueBool() {
		if err := r.applyBackupSchedule(ctx, out.Servers[0].ID, plan); err != nil {
			resp.Diagnostics.AddError("Automatic backups could not be configured", err.Error())
			return
		}
	}
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out serverEnvelope
	if err := r.client.Get(ctx, "/servers/"+state.ID.ValueString(), &out); err != nil {
		handleReadError(ctx, resp, err, "Server")
		return
	}
	resp.Diagnostics.Append(r.apply(&state, out.Server)...)
	imported := isImported(ctx, req.Private)
	// server_type: filled right after an import; follows a plan change made outside Terraform (another plan
	// name). A custom size reported by the API never clears a configured plan - servers resized by older API
	// versions report a custom size although they still have the plan's specs.
	if st := out.Server.ServerType; st != nil && *st != "" {
		if state.ServerType.IsNull() {
			if imported {
				state.ServerType = types.StringValue(*st)
			}
		} else if !sameServerType(ctx, r.client, state.ServerType.ValueString(), *st) {
			state.ServerType = types.StringValue(*st)
		}
	}
	// location: filled right after an import from the reported region (the configured spelling is adopted
	// on the next apply - see ModifyPlan).
	if state.Location.IsNull() && out.Server.Region != "" {
		state.Location = types.StringValue(out.Server.Region)
	}
	if state.BackupAuto.IsNull() {
		// Right after an import: take the current schedule (otherwise backup_* is configuration-authoritative).
		state.BackupAuto, state.BackupFrequency, state.BackupRetention = types.BoolValue(false), types.StringValue("daily"), types.Int64Value(7)
		if b := out.Server.Backup; b != nil {
			state.BackupAuto = types.BoolValue(b.Auto)
			if b.Frequency != "" {
				state.BackupFrequency = types.StringValue(b.Frequency)
			}
			if b.Retention > 0 {
				state.BackupRetention = types.Int64Value(b.Retention)
			}
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	var cfgFirewall types.String
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("firewall_id"), &cfgFirewall)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	// name / firewall_id → in place (PUT /servers/{id}); the server is not recreated. Only changed fields
	// are sent: a field left out stays as it is, an explicit null firewall_id (configured as "") removes
	// the firewall. A firewall_id left out of the configuration plans the prior value - nothing is sent.
	put := map[string]any{}
	if !plan.Name.Equal(state.Name) {
		put["name"] = plan.Name.ValueString()
	}
	if known(plan.FirewallID) && !plan.FirewallID.Equal(state.FirewallID) {
		put["firewall_id"] = refIDBody(plan.FirewallID)
	}
	if len(put) > 0 {
		if err := r.client.Put(ctx, "/servers/"+id, put, nil); err != nil {
			resp.Diagnostics.AddError(serverUpdateErrorTitle(put), err.Error())
			return
		}
	}

	// Size → in-place resize (POST /servers/{id}/actions/resize); the disk only grows.
	body, needed, err := r.resizeBody(ctx, plan, state, isImported(ctx, req.Private))
	if err != nil {
		resp.Diagnostics.AddError("Server could not be resized", err.Error())
		return
	}
	if needed {
		if err := r.client.Post(ctx, "/servers/"+id+"/actions/resize", body, nil); err != nil {
			resp.Diagnostics.AddError("Server could not be resized", err.Error())
			return
		}
	}

	// Automatic backups: on/off + frequency + retention.
	if !plan.BackupAuto.Equal(state.BackupAuto) || !plan.BackupFrequency.Equal(state.BackupFrequency) || !plan.BackupRetention.Equal(state.BackupRetention) {
		if err := r.applyBackupSchedule(ctx, id, plan); err != nil {
			resp.Diagnostics.AddError("Automatic backups could not be configured", err.Error())
			return
		}
	}

	// Refresh the computed fields (vcpu/ram/disk/status/monthly_price).
	var out serverEnvelope
	if err := r.client.Get(ctx, "/servers/"+id, &out); err != nil {
		resp.Diagnostics.AddError("Server could not be read after the update", err.Error())
		return
	}
	plan.RootPassword = state.RootPassword // only returned at creation - keep it
	plannedFirewall := plan.FirewallID
	resp.Diagnostics.Append(r.apply(&plan, out.Server)...)
	plan.FirewallID = firewallIDAfterUpdate(cfgFirewall, plannedFirewall, plan.FirewallID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(clearImported(ctx, resp.Private)...)

	// user_data is never sent here: it only runs at creation (a change of a set value replaces the server -
	// see userDataReplaces). Added to a server that had none, it is recorded only - say so.
	if !userDataSet(state.UserData) && userDataSet(plan.UserData) {
		resp.Diagnostics.Append(userDataNotRunWarning(plan.Name.ValueString()))
	}
	// ip_source likewise: it only decides where a new server's addresses come from.
	if !ipSourceSet(state.IPSource) && ipSourceSet(plan.IPSource) {
		resp.Diagnostics.Append(ipSourceNotAppliedWarning(plan.Name.ValueString()))
	}
}

// serverUpdateErrorTitle - names what a failed PUT /servers/{id} was changing.
func serverUpdateErrorTitle(body map[string]any) string {
	_, name := body["name"]
	_, firewall := body["firewall_id"]
	switch {
	case name && firewall:
		return "Server could not be updated"
	case firewall:
		return "Server firewall could not be changed"
	default:
		return "Server could not be renamed"
	}
}

// resizeBody - the resize request for the planned size, or needed=false when nothing changes.
func (r *serverResource) resizeBody(ctx context.Context, plan, state serverModel, imported bool) (map[string]any, bool, error) {
	if known(plan.ServerType) {
		if known(state.ServerType) && sameServerType(ctx, r.client, plan.ServerType.ValueString(), state.ServerType.ValueString()) {
			return nil, false, nil // the same plan, spelled differently
		}
		// Right after an import the configured plan is adopted without a resize when the server already
		// has its specs. Any other plan change goes to the API - also with equal specs, because the server
		// moves to that plan (and its price).
		if imported && state.ServerType.IsNull() {
			if known(plan.VCPU) && known(plan.RAMGb) && known(plan.DiskGb) && sameSize(plan.VCPU.ValueInt64(), plan.RAMGb.ValueFloat64(), plan.DiskGb.ValueInt64(), state) {
				return nil, false, nil
			}
			if st, found, err := lookupServerType(ctx, r.client, plan.ServerType.ValueString()); err == nil && found && sameSize(st.VCPU, st.RAMGb, st.DiskGb, state) {
				return nil, false, nil
			}
		}
		return map[string]any{"server_type": plan.ServerType.ValueString()}, true, nil
	}

	// Custom size.
	if !known(plan.VCPU) || !known(plan.RAMGb) || !known(plan.DiskGb) {
		return nil, false, fmt.Errorf("a custom size needs vcpu, ram_gb and disk_gb")
	}
	if sameSize(plan.VCPU.ValueInt64(), plan.RAMGb.ValueFloat64(), plan.DiskGb.ValueInt64(), state) {
		return nil, false, nil
	}
	if known(state.DiskGb) && plan.DiskGb.ValueInt64() < state.DiskGb.ValueInt64() {
		return nil, false, fmt.Errorf("disk_gb can only grow (current %d GB, requested %d GB)", state.DiskGb.ValueInt64(), plan.DiskGb.ValueInt64())
	}
	return map[string]any{
		"cpu":     plan.VCPU.ValueInt64(),
		"ram_gb":  int64(plan.RAMGb.ValueFloat64()),
		"disk_gb": plan.DiskGb.ValueInt64(),
	}, true, nil
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/servers/"+state.ID.ValueString())); err != nil {
		detail := err.Error()
		if ErrorCode(err) == "volumes_attached" {
			detail += "\n\nDetach its block volumes first - manage attachments with `tres_volume_attachment` so Terraform detaches them before it deletes the server."
		}
		resp.Diagnostics.AddError("Server could not be deleted", detail)
	}
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importStateWithAdoption(ctx, req, resp, path.Root("id"))
}

func (r *serverResource) apply(m *serverModel, api serverAPI) diag.Diagnostics {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	m.Status = types.StringValue(api.Status)
	m.Region = types.StringValue(api.Region)
	// image, location, server_type = user input (the API reports display names) - not overwritten.
	m.VCPU = types.Int64Value(api.VCPU)
	m.RAMGb = types.Float64Value(api.RAMGb)
	m.DiskGb = types.Int64Value(api.DiskGb)
	m.IPv4Address = types.StringValue(api.PrimaryIP)
	m.IPv6Address = types.StringValue(api.IPv6)
	m.MonthlyPrice = types.Float64Value(api.MonthlyPrice)
	setProjectID(&m.ProjectID, api.ProjectID)
	// firewall_id follows the API ("" = none). Configured, a change outside Terraform is drift; left out
	// of the configuration, UseStateForUnknown plans the refreshed value - no diff.
	m.FirewallID = firewallIDValue(m.FirewallID, api.FirewallID)
	// backup_* = configuration-authoritative (mutable) - applied with an action, never overwritten here.
	var diags diag.Diagnostics
	m.Networks, diags = serverNetworksValue(api.Networks)
	return diags
}

// applyBackupSchedule - POST /servers/{id}/actions/backup-schedule.
func (r *serverResource) applyBackupSchedule(ctx context.Context, id string, m serverModel) error {
	body := map[string]any{"backup_auto": m.BackupAuto.ValueBool()}
	if m.BackupAuto.ValueBool() {
		body["frequency"] = m.BackupFrequency.ValueString()
		body["retention"] = m.BackupRetention.ValueInt64()
	}
	return r.client.Post(ctx, "/servers/"+id+"/actions/backup-schedule", body, nil)
}

// sameSize - whether the given size equals the server's current size (state).
func sameSize(vcpu int64, ramGb float64, diskGb int64, state serverModel) bool {
	if !known(state.VCPU) || !known(state.RAMGb) || !known(state.DiskGb) {
		return false
	}
	return vcpu == state.VCPU.ValueInt64() &&
		math.Abs(ramGb-state.RAMGb.ValueFloat64()) < 0.01 &&
		diskGb == state.DiskGb.ValueInt64()
}

// lookupServerType - finds a plan by name (case-insensitive) or numeric id in GET /server-types.
func lookupServerType(ctx context.Context, c *Client, name string) (serverTypeAPI, bool, error) {
	var out serverTypesResp
	if err := c.Get(ctx, "/server-types", &out); err != nil {
		return serverTypeAPI{}, false, err
	}
	for _, t := range out.ServerTypes {
		if strings.EqualFold(t.Name, name) || strconv.FormatInt(t.ID, 10) == name {
			return t, true, nil
		}
	}
	return serverTypeAPI{}, false, nil
}

// sameServerType - whether two references (plan name, case-insensitive, or numeric id) name the same plan.
func sameServerType(ctx context.Context, c *Client, a, b string) bool {
	if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
		return true
	}
	_, errA := strconv.ParseInt(a, 10, 64)
	_, errB := strconv.ParseInt(b, 10, 64)
	if (errA != nil && errB != nil) || c == nil {
		return false // two different names
	}
	ta, okA, errA := lookupServerType(ctx, c, a)
	tb, okB, errB := lookupServerType(ctx, c, b)
	return errA == nil && errB == nil && okA && okB && ta.ID == tb.ID
}

// sshKeyIDs - tres_ssh_key IDs are numeric strings; the API takes integers.
func sshKeyIDs(ctx context.Context, list types.List) ([]int64, error) {
	var strIDs []string
	if diags := list.ElementsAs(ctx, &strIDs, false); diags.HasError() {
		return nil, fmt.Errorf("ssh_keys must be a list of strings")
	}
	ids := make([]int64, 0, len(strIDs))
	for _, s := range strIDs {
		n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not an SSH key ID (use tres_ssh_key.<name>.id)", s)
		}
		ids = append(ids, n)
	}
	return ids, nil
}

// wholeNumberValidator - RAM is sized in whole GB.
type wholeNumberValidator struct{}

func (wholeNumberValidator) Description(context.Context) string {
	return "value must be a whole number"
}
func (v wholeNumberValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (wholeNumberValidator) ValidateFloat64(_ context.Context, req validator.Float64Request, resp *validator.Float64Response) {
	if !known(req.ConfigValue) {
		return
	}
	if f := req.ConfigValue.ValueFloat64(); f != math.Trunc(f) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("Must be a whole number of GB, got %v.", f))
	}
}

var (
	_ resource.Resource                     = &serverResource{}
	_ resource.ResourceWithImportState      = &serverResource{}
	_ resource.ResourceWithModifyPlan       = &serverResource{}
	_ resource.ResourceWithConfigValidators = &serverResource{}
)
