package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type databaseResource struct{ client *Client }

func NewDatabaseResource() resource.Resource { return &databaseResource{} }

type databaseModel struct {
	ID           types.String  `tfsdk:"id"`
	PlanID       types.Int64   `tfsdk:"plan_id"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	Label        types.String  `tfsdk:"label"`
	DBName       types.String  `tfsdk:"db_name"`
	DBUser       types.String  `tfsdk:"db_user"`
	ProjectID    types.Int64   `tfsdk:"project_id"`
	AutoBackup   types.Bool    `tfsdk:"auto_backup"`
	AllowedIPs   types.Set     `tfsdk:"allowed_ips"`
	Engine       types.String  `tfsdk:"engine"`
	Version      types.String  `tfsdk:"version"`
	Status       types.String  `tfsdk:"status"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	Host         types.String  `tfsdk:"host"`
	Port         types.Int64   `tfsdk:"port"`
	Password     types.String  `tfsdk:"password"`
	URI          types.String  `tfsdk:"uri"`
	Created      types.String  `tfsdk:"created"`
}

type databaseAPI struct {
	ID           string           `json:"id"`
	Label        string           `json:"label"`
	Engine       string           `json:"engine"`
	Version      string           `json:"version"`
	Status       string           `json:"status"`
	VCPU         int64            `json:"vcpu"`
	RAMGb        float64          `json:"ram_gb"`
	DiskGb       int64            `json:"disk_gb"`
	MonthlyPrice float64          `json:"monthly_price"`
	Currency     string           `json:"currency"`
	AutoBackup   bool             `json:"auto_backup"`
	Created      string           `json:"created"`
	ProjectID    *int64           `json:"project_id"`
	PlanID       *int64           `json:"plan_id"`     // newer API versions
	Connection   *dbConnAPI       `json:"connection"`  // show'da iç içe; create'te üst düzey
	AllowedIPs   []dbAllowedIPAPI `json:"allowed_ips"` // yalnız show
}

type dbConnAPI struct {
	Host     string `json:"host"`
	Port     int64  `json:"port"`
	Database string `json:"database"`
	Username string `json:"username"`
	Password string `json:"password"`
	URI      string `json:"uri"`
}

type dbAllowedIPAPI struct {
	IP    string `json:"ip"`
	Label string `json:"label"`
}

type databaseEnvelope struct {
	Database databaseAPI `json:"database"`
}

type databaseCreateResp struct {
	Database   databaseAPI `json:"database"`
	Connection *dbConnAPI  `json:"connection"`
}

func (r *databaseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database"
}

func (r *databaseResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	// UseStateForUnknown FIRST: an unconfigured computed value must not read as "changed" (→ replace) on an unrelated update.
	repStr := []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A managed database (DBaaS): MySQL, PostgreSQL, Valkey, or MongoDB. The engine and version are determined by `plan_id` (GET `/database-types`). Access is closed by default — use `allowed_ips` to connect.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"plan_id": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Plan ID (GET `/database-types`). Determines the engine, version, and compute. Changing it resizes the database (the engine must stay the same; data is preserved).",
			},
			"disk_gb": schema.Int64Attribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Usable disk (GB). Can only be increased; defaults to the plan minimum.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"label":   schema.StringAttribute{Optional: true, MarkdownDescription: "Display name (set on creation)."},
			"db_name": schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Database name (letters, digits, underscores). Changing it recreates the database.", PlanModifiers: repStr},
			"db_user": schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Application user. Changing it recreates the database.", PlanModifiers: repStr},
			"project_id": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: projectIDDescription,
				PlanModifiers:       projectIDModifiers(),
			},
			"auto_backup": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Daily automatic backups (billed per GB-month).",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"allowed_ips": schema.SetAttribute{
				ElementType:         types.StringType,
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Set of IP/CIDR ranges allowed to connect (firewall). Not managed if omitted.",
				PlanModifiers:       []planmodifier.Set{setplanmodifier.UseStateForUnknown()},
			},
			"engine":        schema.StringAttribute{Computed: true, MarkdownDescription: "`mysql` | `postgres` | `valkey` | `mongodb`"},
			"version":       schema.StringAttribute{Computed: true},
			"status":        schema.StringAttribute{Computed: true},
			"vcpu":          schema.Int64Attribute{Computed: true},
			"ram_gb":        schema.Float64Attribute{Computed: true},
			"monthly_price": schema.Float64Attribute{Computed: true},
			"currency":      schema.StringAttribute{Computed: true},
			"host":          schema.StringAttribute{Computed: true, MarkdownDescription: "Connection host (IP)."},
			"port":          schema.Int64Attribute{Computed: true},
			"password":      schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Connection password."},
			"uri":           schema.StringAttribute{Computed: true, Sensitive: true, MarkdownDescription: "Example connection URI."},
			"created":       schema.StringAttribute{Computed: true},
		},
	}
}

func (r *databaseResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *databaseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := map[string]any{"plan_id": plan.PlanID.ValueInt64()}
	if !plan.DiskGb.IsNull() && !plan.DiskGb.IsUnknown() {
		body["disk_gb"] = plan.DiskGb.ValueInt64()
	}
	if !plan.Label.IsNull() {
		body["label"] = plan.Label.ValueString()
	}
	if !plan.DBName.IsNull() && !plan.DBName.IsUnknown() {
		body["db_name"] = plan.DBName.ValueString()
	}
	if !plan.DBUser.IsNull() && !plan.DBUser.IsUnknown() {
		body["db_user"] = plan.DBUser.ValueString()
	}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}

	var out databaseCreateResp
	if err := r.client.Post(ctx, "/databases", body, &out); err != nil {
		resp.Diagnostics.AddError("Veritabanı oluşturulamadı", err.Error())
		return
	}
	if out.Connection == nil {
		resp.Diagnostics.AddError("Beklenmeyen yanıt", "API bağlantı bilgisi döndürmedi.")
		return
	}
	r.apply(&plan, out.Database, out.Connection)

	// Erişim varsayılan kapalı — istenen IP'leri ekle.
	wantIPs := dbStringSet(ctx, plan.AllowedIPs)
	for _, ip := range wantIPs {
		if err := r.client.Post(ctx, "/databases/"+out.Database.ID+"/actions/allow-ip", map[string]any{"ip": ip}, nil); err != nil {
			resp.Diagnostics.AddError("IP izni eklenemedi", err.Error())
			return
		}
	}
	ipSet, d := types.SetValueFrom(ctx, types.StringType, wantIPs)
	resp.Diagnostics.Append(d...)
	plan.AllowedIPs = ipSet

	// Otomatik yedek istendiyse aç.
	if plan.AutoBackup.ValueBool() {
		if err := r.client.Post(ctx, "/databases/"+out.Database.ID+"/actions/auto-backup", map[string]any{"enabled": true}, nil); err != nil {
			resp.Diagnostics.AddError("Otomatik yedek açılamadı", err.Error())
			return
		}
		plan.AutoBackup = types.BoolValue(true)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *databaseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out databaseEnvelope
	if err := r.client.Get(ctx, "/databases/"+state.ID.ValueString()+"?password=true", &out); err != nil {
		handleReadError(ctx, resp, err, "Database")
		return
	}
	r.apply(&state, out.Database, out.Database.Connection)

	ips := make([]string, 0, len(out.Database.AllowedIPs))
	for _, e := range out.Database.AllowedIPs {
		ips = append(ips, e.IP)
	}
	ipSet, d := types.SetValueFrom(ctx, types.StringType, ips)
	resp.Diagnostics.Append(d...)
	state.AllowedIPs = ipSet

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *databaseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state databaseModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	// Boyut (plan ve/veya disk) değiştiyse yeniden boyutlandır. İçe aktarmadan sonra state'te plan_id yoksa
	// (API bildirmiyorsa) yapılandırmadaki plan BENİMSENİR — yalnız disk farkı yeniden boyutlandırır.
	planChanged := !state.PlanID.IsNull() && plan.PlanID.ValueInt64() != state.PlanID.ValueInt64()
	if planChanged || (known(plan.DiskGb) && plan.DiskGb.ValueInt64() != state.DiskGb.ValueInt64()) {
		body := map[string]any{"plan_id": plan.PlanID.ValueInt64()}
		if !plan.DiskGb.IsNull() && !plan.DiskGb.IsUnknown() {
			body["disk_gb"] = plan.DiskGb.ValueInt64()
		}
		if err := r.client.Post(ctx, "/databases/"+id+"/actions/resize", body, nil); err != nil {
			resp.Diagnostics.AddError("Boyut değiştirilemedi", err.Error())
			return
		}
	}

	// Otomatik yedek değiştiyse aç/kapat.
	if plan.AutoBackup.ValueBool() != state.AutoBackup.ValueBool() {
		if err := r.client.Post(ctx, "/databases/"+id+"/actions/auto-backup", map[string]any{"enabled": plan.AutoBackup.ValueBool()}, nil); err != nil {
			resp.Diagnostics.AddError("Otomatik yedek değiştirilemedi", err.Error())
			return
		}
	}

	// İzinli IP kümesi değiştiyse ekle/çıkar.
	want := dbStringSet(ctx, plan.AllowedIPs)
	have := dbStringSet(ctx, state.AllowedIPs)
	for _, ip := range dbSetSub(want, have) { // eklenecekler
		if err := r.client.Post(ctx, "/databases/"+id+"/actions/allow-ip", map[string]any{"ip": ip}, nil); err != nil {
			resp.Diagnostics.AddError("IP izni eklenemedi", err.Error())
			return
		}
	}
	for _, ip := range dbSetSub(have, want) { // kaldırılacaklar
		if err := r.client.Post(ctx, "/databases/"+id+"/actions/revoke-ip", map[string]any{"ip": ip}, nil); err != nil {
			resp.Diagnostics.AddError("IP izni kaldırılamadı", err.Error())
			return
		}
	}

	// Güncel durumu API'den tazele (fiyat/disk/durum) — computed alanlar bilinir olmalı, aksi hâlde
	// Terraform "inconsistent result" verir; bu yüzden okuma ZORUNLU.
	var out databaseEnvelope
	if err := r.client.Get(ctx, "/databases/"+id+"?password=true", &out); err != nil {
		resp.Diagnostics.AddError("Güncel durum okunamadı", err.Error())
		return
	}
	r.apply(&plan, out.Database, out.Database.Connection)
	ipSet, d := types.SetValueFrom(ctx, types.StringType, want)
	resp.Diagnostics.Append(d...)
	plan.AllowedIPs = ipSet

	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *databaseResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state databaseModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/databases/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Veritabanı silinemedi", err.Error())
	}
}

func (r *databaseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// apply — API alanlarını modele işler. plan_id/label/project_id KULLANICI girdisidir (config-otoriter) → EZİLMEZ.
func (r *databaseResource) apply(m *databaseModel, api databaseAPI, conn *dbConnAPI) {
	m.ID = types.StringValue(api.ID)
	m.Engine = types.StringValue(api.Engine)
	m.Version = types.StringValue(api.Version)
	m.Status = types.StringValue(api.Status)
	m.VCPU = types.Int64Value(api.VCPU)
	m.RAMGb = types.Float64Value(api.RAMGb)
	m.DiskGb = types.Int64Value(api.DiskGb)
	m.MonthlyPrice = types.Float64Value(api.MonthlyPrice)
	m.Currency = types.StringValue(api.Currency)
	m.AutoBackup = types.BoolValue(api.AutoBackup)
	m.Created = types.StringValue(api.Created)
	setProjectID(&m.ProjectID, api.ProjectID)
	if api.PlanID != nil {
		m.PlanID = types.Int64Value(*api.PlanID)
	}

	if conn != nil {
		m.DBName = types.StringValue(conn.Database)
		m.DBUser = types.StringValue(conn.Username)
		m.Host = types.StringValue(conn.Host)
		m.Port = types.Int64Value(conn.Port)
		m.Password = types.StringValue(conn.Password)
		m.URI = types.StringValue(conn.URI)
	}
}

// dbStringSet — types.Set → []string (null/unknown → boş).
func dbStringSet(ctx context.Context, s types.Set) []string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	var out []string
	s.ElementsAs(ctx, &out, false)
	return out
}

// dbSetSub — a kümesinde olup b'de olmayanlar.
func dbSetSub(a, b []string) []string {
	in := make(map[string]bool, len(b))
	for _, v := range b {
		in[v] = true
	}
	out := make([]string, 0)
	for _, v := range a {
		if !in[v] {
			out = append(out, v)
		}
	}
	return out
}

var (
	_ resource.Resource                = &databaseResource{}
	_ resource.ResourceWithImportState = &databaseResource{}
)
