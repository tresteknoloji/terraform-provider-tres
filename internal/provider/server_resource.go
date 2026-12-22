package provider

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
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
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	RootPassword types.String  `tfsdk:"root_password"`
	// Otomatik yedek (config-otoriter — apply'da API'den senkronlanmaz; değişince backup-schedule çağrılır).
	BackupAuto      types.Bool   `tfsdk:"backup_auto"`
	BackupFrequency types.String `tfsdk:"backup_frequency"`
	BackupRetention types.Int64  `tfsdk:"backup_retention"`
}

type serverAPI struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Status       string  `json:"status"`
	Region       string  `json:"region"`
	Image        string  `json:"image"`
	VCPU         int64   `json:"vcpu"`
	RAMGb        float64 `json:"ram_gb"`
	DiskGb       int64   `json:"disk_gb"`
	PrimaryIP    string  `json:"primary_ip"`
	IPv6         string  `json:"ipv6"`
	MonthlyPrice float64 `json:"monthly_price"`
}

type serverEnvelope struct {
	Server serverAPI `json:"server"`
}

type serverCreateResp struct {
	Servers       []serverAPI `json:"servers"`
	RootPasswords []string    `json:"root_passwords"`
}

func (r *serverResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (r *serverResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **cloud server** (virtual machine). Size it with a plan (`server_type`) **or** a custom spec (`vcpu` + `ram_gb` + `disk_gb`). `name`, `server_type` and the custom spec are updated **in place** (rename / resize — the server is NOT destroyed; the disk only grows); changing `location`, `image`, `ipv4`, `ipv6`, `ssh_keys` or `password` forces the server to be recreated (create/delete).",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, MarkdownDescription: "Server ID (uuid).", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":        schema.StringAttribute{Required: true, MarkdownDescription: "Server name (hostname). **Mutable** — a change renames the server in place (no replacement)."},
			"location":    schema.StringAttribute{Required: true, MarkdownDescription: "Region name/slug (GET `/locations`). Changing it **forces a new server**.", PlanModifiers: repStr},
			"image":       schema.StringAttribute{Required: true, MarkdownDescription: "Operating-system slug (e.g. `ubuntu-24.04`, GET `/images`). Changing it **forces a new server**.", PlanModifiers: repStr},
			"server_type": schema.StringAttribute{Optional: true, MarkdownDescription: "Plan name (e.g. `TRS-1`, GET `/server-types`). **Mutable** — a change **resizes** the server in place (disk grows only; a brief migration may occur). Conflicts with `vcpu`, `ram_gb` and `disk_gb`."},
			"ssh_keys": schema.ListAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				MarkdownDescription: "SSH key IDs (use `tres_ssh_key.id`).",
				PlanModifiers:       []planmodifier.List{listplanmodifier.RequiresReplace()},
			},
			"ipv4":          schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(true), MarkdownDescription: "Attach a primary IPv4 address (default `true`). Changing it **forces a new server**.", PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}},
			"ipv6":          schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Attach an IPv6 address (default `false`). Changing it **forces a new server**.", PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()}},
			"password":      schema.StringAttribute{Optional: true, Sensitive: true, MarkdownDescription: "Root password (generated if empty).", PlanModifiers: repStr},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Current status (`running`, `provisioning`, …)."},
			"region":        schema.StringAttribute{Computed: true, MarkdownDescription: "Region the server runs in."},
			"vcpu":          schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: "Number of vCPUs. Set it (with `ram_gb` and `disk_gb`) for a **custom spec** instead of `server_type`; otherwise it is read from the plan. **Mutable** — a change resizes the server in place."},
			"ram_gb":        schema.Float64Attribute{Optional: true, Computed: true, MarkdownDescription: "Memory in GB. Set it (with `vcpu` and `disk_gb`) for a **custom spec** instead of `server_type`; otherwise it is read from the plan. **Mutable** — a change resizes the server in place."},
			"disk_gb":       schema.Int64Attribute{Optional: true, Computed: true, MarkdownDescription: "Disk size in GB. Set it (with `vcpu` and `ram_gb`) for a **custom spec** instead of `server_type`; otherwise it is read from the plan. **Mutable** — it can only grow; a decrease is rejected at plan time."},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Primary IPv4 address (empty if `ipv4 = false`)."},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "IPv6 address (empty if `ipv6 = false`)."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Estimated monthly price."},
			"root_password": schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Only returned on creation (an SSH key is recommended)."},
			"backup_auto": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Enable automatic scheduled off-site backups (default `false`). Kept newest `backup_retention`; the first backup runs immediately.",
			},
			"backup_frequency": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("daily"),
				MarkdownDescription: "Automatic backup frequency: `daily` or `weekly` (default `daily`). Applies when `backup_auto = true`.",
			},
			"backup_retention": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(7),
				MarkdownDescription: "How many automatic backups to keep — newest N, older pruned (default `7`). Applies when `backup_auto = true`.",
			},
		},
	}
}

func (r *serverResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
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
	if !plan.ServerType.IsNull() {
		body["server_type"] = plan.ServerType.ValueString()
	} else {
		// Özel boyut: paket yerine cpu/ram_gb/disk_gb (ValidateConfig üçünün de verildiğini garanti eder).
		body["cpu"] = plan.VCPU.ValueInt64()
		body["ram_gb"] = plan.RAMGb.ValueFloat64()
		body["disk_gb"] = plan.DiskGb.ValueInt64()
	}
	if !plan.Password.IsNull() && plan.Password.ValueString() != "" {
		body["password"] = plan.Password.ValueString()
	}
	if !plan.SSHKeys.IsNull() {
		var strIDs []string
		resp.Diagnostics.Append(plan.SSHKeys.ElementsAs(ctx, &strIDs, false)...)
		ids := make([]int64, 0, len(strIDs))
		for _, s := range strIDs {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				ids = append(ids, n)
			}
		}
		body["ssh_keys"] = ids
	}

	var out serverCreateResp
	if err := r.client.Post("/servers", body, &out); err != nil {
		resp.Diagnostics.AddError("Sunucu oluşturulamadı", err.Error())
		return
	}
	if len(out.Servers) == 0 {
		resp.Diagnostics.AddError("Beklenmeyen yanıt", "API sunucu döndürmedi.")
		return
	}
	r.apply(&plan, out.Servers[0])
	if len(out.RootPasswords) > 0 {
		plan.RootPassword = types.StringValue(out.RootPasswords[0])
	} else {
		plan.RootPassword = types.StringNull()
	}

	// Otomatik yedek isteniyorsa programı ayarla (create body'de değil, ayrı action).
	if plan.BackupAuto.ValueBool() {
		if err := r.applyBackupSchedule(out.Servers[0].ID, plan); err != nil {
			resp.Diagnostics.AddError("Otomatik yedek ayarlanamadı", err.Error())
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *serverResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out serverEnvelope
	if err := r.client.Get("/servers/"+state.ID.ValueString(), &out); err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read resource", err.Error())
		return
	}
	r.apply(&state, out.Server)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *serverResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	// name → in-place yeniden adlandır (PUT /servers/{id}); sunucu silinmez.
	if !plan.Name.Equal(state.Name) {
		if err := r.client.Put("/servers/"+id, map[string]any{"name": plan.Name.ValueString()}, nil); err != nil {
			resp.Diagnostics.AddError("Sunucu yeniden adlandırılamadı", err.Error())
			return
		}
	}

	// server_type ya da özel boyut → in-place boyutlandır (POST /servers/{id}/actions/resize); disk yalnız büyür.
	if body := resizeBody(plan, state); body != nil {
		if err := r.client.Post("/servers/"+id+"/actions/resize", body, nil); err != nil {
			resp.Diagnostics.AddError("Sunucu boyutlandırılamadı", err.Error())
			return
		}
	}

	// Otomatik yedek ayarı değiştiyse uygula (aç/kapa + sıklık + saklama).
	if !plan.BackupAuto.Equal(state.BackupAuto) || !plan.BackupFrequency.Equal(state.BackupFrequency) || !plan.BackupRetention.Equal(state.BackupRetention) {
		if err := r.applyBackupSchedule(id, plan); err != nil {
			resp.Diagnostics.AddError("Otomatik yedek ayarlanamadı", err.Error())
			return
		}
	}

	// Güncel computed alanları (vcpu/ram/disk/status/monthly_price) API'den oku.
	var out serverEnvelope
	if err := r.client.Get("/servers/"+id, &out); err != nil {
		resp.Diagnostics.AddError("Sunucu okunamadı", err.Error())
		return
	}
	plan.RootPassword = state.RootPassword // create'te dönen değer korunur
	r.apply(&plan, out.Server)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *serverResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state serverModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/servers/" + state.ID.ValueString()); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Sunucu silinemedi", err.Error())
	}
}

func (r *serverResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *serverResource) apply(m *serverModel, api serverAPI) {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	m.Status = types.StringValue(api.Status)
	m.Region = types.StringValue(api.Region)
	// image, location, server_type = kullanıcı girdisi (RequiresReplace) — API görünen-adıyla EZİLMEZ.
	m.VCPU = types.Int64Value(api.VCPU)
	m.RAMGb = types.Float64Value(api.RAMGb)
	m.DiskGb = types.Int64Value(api.DiskGb)
	m.IPv4Address = types.StringValue(api.PrimaryIP)
	m.IPv6Address = types.StringValue(api.IPv6)
	m.MonthlyPrice = types.Float64Value(api.MonthlyPrice)
	// backup_* = config-otoriter (RequiresReplace değil, mutable) — apply EZMEZ; Create/Update action ile uygular.
}

// applyBackupSchedule — otomatik yedek programını ayarlar (POST /servers/{id}/actions/backup-schedule).
func (r *serverResource) applyBackupSchedule(id string, m serverModel) error {
	body := map[string]any{"backup_auto": m.BackupAuto.ValueBool()}
	if m.BackupAuto.ValueBool() {
		body["frequency"] = m.BackupFrequency.ValueString()
		body["retention"] = m.BackupRetention.ValueInt64()
	}
	return r.client.Post("/servers/"+id+"/actions/backup-schedule", body, nil)
}

// resizeBody — plan ile state arasında boyut farkı varsa resize isteğinin gövdesini döndürür, yoksa nil.
// Paket verilmişse paket adı gider; paket yoksa (özel boyut) değişen cpu/ram_gb/disk_gb gider.
func resizeBody(plan, state serverModel) map[string]any {
	if !plan.ServerType.IsNull() && plan.ServerType.ValueString() != "" {
		if plan.ServerType.Equal(state.ServerType) {
			return nil
		}
		return map[string]any{"server_type": plan.ServerType.ValueString()}
	}
	if plan.VCPU.IsUnknown() || plan.RAMGb.IsUnknown() || plan.DiskGb.IsUnknown() {
		return nil
	}
	if plan.VCPU.Equal(state.VCPU) && plan.RAMGb.Equal(state.RAMGb) && plan.DiskGb.Equal(state.DiskGb) {
		return nil
	}
	return map[string]any{
		"cpu":     plan.VCPU.ValueInt64(),
		"ram_gb":  plan.RAMGb.ValueFloat64(),
		"disk_gb": plan.DiskGb.ValueInt64(),
	}
}

// ValidateConfig — boyut ya paketle (server_type) ya da özel boyutla (vcpu + ram_gb + disk_gb) verilir.
func (r *serverResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg serverModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	custom := map[string]bool{
		"vcpu":    !cfg.VCPU.IsNull(),
		"ram_gb":  !cfg.RAMGb.IsNull(),
		"disk_gb": !cfg.DiskGb.IsNull(),
	}
	set := 0
	for _, v := range custom {
		if v {
			set++
		}
	}
	if !cfg.ServerType.IsNull() {
		for name, v := range custom {
			if v {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Conflicting server size",
					fmt.Sprintf("`%s` cannot be combined with `server_type`: size the server with a plan or with a custom spec (`vcpu` + `ram_gb` + `disk_gb`).", name))
			}
		}
		return
	}
	if cfg.ServerType.IsUnknown() {
		return
	}
	if set != 3 {
		resp.Diagnostics.AddError("Missing server size",
			"Set `server_type` (a plan, GET /server-types) or all of `vcpu`, `ram_gb` and `disk_gb` (a custom spec).")
	}
}

// ModifyPlan — disk küçültülemez; hatayı apply yerine plan aşamasında verir.
func (r *serverResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state serverModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if plan.DiskGb.IsUnknown() || plan.DiskGb.IsNull() || state.DiskGb.IsNull() {
		return
	}
	if plan.DiskGb.ValueInt64() < state.DiskGb.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("disk_gb"), "Disk cannot be shrunk",
			fmt.Sprintf("disk_gb can only grow (current %d GB, planned %d GB).", state.DiskGb.ValueInt64(), plan.DiskGb.ValueInt64()))
	}
}

// waitForServerRunning — sunucu `running` olana kadar bekler (volume bağlama gibi işlemler çalışan sunucu ister).
func waitForServerRunning(ctx context.Context, c *Client, id string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		var out serverEnvelope
		if err := c.Get("/servers/"+id, &out); err != nil {
			return err
		}
		if out.Server.Status == "running" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("server %s is %q after %s, expected running", id, out.Server.Status, timeout)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.PollInterval):
		}
	}
}

var (
	_ resource.Resource                   = &serverResource{}
	_ resource.ResourceWithImportState    = &serverResource{}
	_ resource.ResourceWithValidateConfig = &serverResource{}
	_ resource.ResourceWithModifyPlan     = &serverResource{}
)
