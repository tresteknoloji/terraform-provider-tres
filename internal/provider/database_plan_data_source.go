package provider

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type databasePlanDataSource struct{ client *Client }

func NewDatabasePlanDataSource() datasource.DataSource { return &databasePlanDataSource{} }

type databasePlanModel struct {
	Engine      types.String  `tfsdk:"engine"`
	Version     types.String  `tfsdk:"version"`
	RAMGb       types.Float64 `tfsdk:"ram_gb"`
	ID          types.Int64   `tfsdk:"id"`
	VCPU        types.Int64   `tfsdk:"vcpu"`
	Name        types.String  `tfsdk:"name"`
	BaseMonthly types.Float64 `tfsdk:"base_monthly_price"`
	Currency    types.String  `tfsdk:"currency"`
	MinDiskGb   types.Int64   `tfsdk:"min_disk_gb"`
}

type dbPlanAPI struct {
	ID          int64   `json:"id"`
	Engine      string  `json:"engine"`
	Version     string  `json:"version"`
	Name        string  `json:"name"`
	VCPU        int64   `json:"vcpu"`
	RAMGb       float64 `json:"ram_gb"`
	BaseMonthly float64 `json:"base_monthly_price"`
	Currency    string  `json:"currency"`
	MinDiskGb   int64   `json:"min_disk_gb"`
}

type dbTypesResp struct {
	DatabaseTypes []dbPlanAPI `json:"database_types"`
}

func (d *databasePlanDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database_plan"
}

func (d *databasePlanDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A managed database plan — looked up by engine + version + size (`ram_gb`), returns `plan_id` and specs (for `tres_database.plan_id`). If no version is given, the newest is selected.",
		Attributes: map[string]schema.Attribute{
			"engine":             schema.StringAttribute{Required: true, MarkdownDescription: "`mysql` | `postgres` | `valkey` | `mongodb`"},
			"version":            schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Engine version (e.g. `8.4`). If omitted, the newest version is selected; the resolved version is returned."},
			"ram_gb":             schema.Float64Attribute{Required: true, MarkdownDescription: "Memory (GB) — selects the size (e.g. `1`, `4`, `8`)."},
			"id":                 schema.Int64Attribute{Computed: true, MarkdownDescription: "`plan_id` — assign to `tres_database.plan_id`."},
			"vcpu":               schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of vCPU cores."},
			"name":               schema.StringAttribute{Computed: true, MarkdownDescription: "Plan name (e.g. `MySQL 8.4 — Standard`)."},
			"base_monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly compute price (excluding disk)."},
			"currency":           schema.StringAttribute{Computed: true, MarkdownDescription: "Currency (e.g. `TRY`, `USD`)."},
			"min_disk_gb":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Minimum disk (GB)."},
		},
	}
}

func (d *databasePlanDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *databasePlanDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg databasePlanModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var out dbTypesResp
	if err := d.client.Get(ctx, "/database-types", &out); err != nil {
		resp.Diagnostics.AddError("database-types çekilemedi", err.Error())
		return
	}

	engine := strings.ToLower(strings.TrimSpace(cfg.Engine.ValueString()))
	var enginePlans []dbPlanAPI
	for _, p := range out.DatabaseTypes {
		if p.Engine == engine {
			enginePlans = append(enginePlans, p)
		}
	}
	if len(enginePlans) == 0 {
		resp.Diagnostics.AddError("Motor bulunamadı", fmt.Sprintf("'%s' için plan yok — geçerli motorlar GET /database-types çıktısında.", engine))
		return
	}

	// Sürüm verildiyse onu kullan; yoksa en yeni sürümü seç.
	version := strings.TrimSpace(cfg.Version.ValueString())
	if version == "" {
		version = newestDBVersion(enginePlans)
	}

	// (motor, sürüm, ram_gb) → tek plan.
	want := cfg.RAMGb.ValueFloat64()
	var availRAM []string
	for _, p := range enginePlans {
		if p.Version != version {
			continue
		}
		availRAM = append(availRAM, strconv.FormatFloat(p.RAMGb, 'g', -1, 64))
		if math.Abs(p.RAMGb-want) < 0.01 {
			cfg.ID = types.Int64Value(p.ID)
			cfg.Version = types.StringValue(p.Version)
			cfg.RAMGb = types.Float64Value(p.RAMGb)
			cfg.VCPU = types.Int64Value(p.VCPU)
			cfg.Name = types.StringValue(p.Name)
			cfg.BaseMonthly = types.Float64Value(p.BaseMonthly)
			cfg.Currency = types.StringValue(p.Currency)
			cfg.MinDiskGb = types.Int64Value(p.MinDiskGb)
			resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
			return
		}
	}

	if len(availRAM) == 0 {
		resp.Diagnostics.AddError("Sürüm bulunamadı", fmt.Sprintf("%s için '%s' sürümü yok — GET /database-types çıktısına bakın.", engine, version))
		return
	}
	resp.Diagnostics.AddError("Boyut bulunamadı", fmt.Sprintf("%s %s için ram_gb=%g yok. Mevcut ram_gb: %s", engine, version, want, strings.Join(availRAM, ", ")))
}

// newestDBVersion — motorun en yeni sürümü (segment-bazlı sayısal karşılaştırma: "8.4" > "8.0", "18" > "9").
func newestDBVersion(plans []dbPlanAPI) string {
	seen := map[string]bool{}
	var vs []string
	for _, p := range plans {
		if !seen[p.Version] {
			seen[p.Version] = true
			vs = append(vs, p.Version)
		}
	}
	sort.Slice(vs, func(i, j int) bool { return cmpVersion(vs[i], vs[j]) > 0 })
	if len(vs) == 0 {
		return ""
	}
	return vs[0]
}

// cmpVersion — noktayla ayrılmış sayısal segmentleri karşılaştırır. a>b ise +1, a<b ise -1, eşitse 0.
func cmpVersion(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		var ai, bi int
		if i < len(as) {
			ai, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			bi, _ = strconv.Atoi(bs[i])
		}
		if ai != bi {
			if ai > bi {
				return 1
			}
			return -1
		}
	}
	return 0
}

var _ datasource.DataSource = &databasePlanDataSource{}
