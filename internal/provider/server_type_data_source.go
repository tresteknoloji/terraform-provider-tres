package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type serverTypeDataSource struct{ client *Client }

func NewServerTypeDataSource() datasource.DataSource { return &serverTypeDataSource{} }

type serverTypeModel struct {
	Name         types.String  `tfsdk:"name"`
	ID           types.Int64   `tfsdk:"id"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
}

type serverTypeAPI struct {
	ID           int64   `json:"id"`
	Name         string  `json:"name"`
	VCPU         int64   `json:"vcpu"`
	RAMGb        float64 `json:"ram_gb"`
	DiskGb       int64   `json:"disk_gb"`
	MonthlyPrice float64 `json:"monthly_price"`
}

type serverTypesResp struct {
	ServerTypes []serverTypeAPI `json:"server_types"`
}

func (d *serverTypeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server_type"
}

func (d *serverTypeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A server type (package) — looked up by name, returns the id and specs (for `tres_server.server_type`).",
		Attributes: map[string]schema.Attribute{
			"name":          schema.StringAttribute{Required: true, MarkdownDescription: "Package name (e.g. `TRS-1`)."},
			"id":            schema.Int64Attribute{Computed: true},
			"vcpu":          schema.Int64Attribute{Computed: true},
			"ram_gb":        schema.Float64Attribute{Computed: true},
			"disk_gb":       schema.Int64Attribute{Computed: true},
			"monthly_price": schema.Float64Attribute{Computed: true},
		},
	}
}

func (d *serverTypeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *serverTypeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg serverTypeModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out serverTypesResp
	if err := d.client.Get(ctx, "/server-types", &out); err != nil {
		resp.Diagnostics.AddError("server-types çekilemedi", err.Error())
		return
	}
	name := cfg.Name.ValueString()
	for _, t := range out.ServerTypes {
		if t.Name == name {
			cfg.ID = types.Int64Value(t.ID)
			cfg.VCPU = types.Int64Value(t.VCPU)
			cfg.RAMGb = types.Float64Value(t.RAMGb)
			cfg.DiskGb = types.Int64Value(t.DiskGb)
			cfg.MonthlyPrice = types.Float64Value(t.MonthlyPrice)
			resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
			return
		}
	}
	resp.Diagnostics.AddError("Paket bulunamadı", fmt.Sprintf("'%s' adlı paket yok — GET /server-types listesine bakın.", name))
}

var _ datasource.DataSource = &serverTypeDataSource{}
