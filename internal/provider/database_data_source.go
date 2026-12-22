package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type databaseDataSource struct{ client *Client }

func NewDatabaseDataSource() datasource.DataSource { return &databaseDataSource{} }

type databaseDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Label        types.String  `tfsdk:"label"`
	Engine       types.String  `tfsdk:"engine"`
	Version      types.String  `tfsdk:"version"`
	Status       types.String  `tfsdk:"status"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	AutoBackup   types.Bool    `tfsdk:"auto_backup"`
}

func (d *databaseDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_database"
}

func (d *databaseDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **managed database** by its ID — use it to reference the database or inspect one before an import. (Connection secrets are only returned by the `tres_database` resource.)",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Required: true, MarkdownDescription: "Database ID (uuid)."},
			"label":         schema.StringAttribute{Computed: true, MarkdownDescription: "Label / name."},
			"engine":        schema.StringAttribute{Computed: true, MarkdownDescription: "Engine (e.g. `mysql`)."},
			"version":       schema.StringAttribute{Computed: true, MarkdownDescription: "Engine version."},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"vcpu":          schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of vCPUs."},
			"ram_gb":        schema.Float64Attribute{Computed: true, MarkdownDescription: "Memory (GB)."},
			"disk_gb":       schema.Int64Attribute{Computed: true, MarkdownDescription: "Disk size (GB)."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
			"auto_backup":   schema.BoolAttribute{Computed: true, MarkdownDescription: "Whether automatic backups are enabled."},
		},
	}
}

func (d *databaseDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *databaseDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg databaseDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out databaseEnvelope
	if err := d.client.Get(ctx, "/databases/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Database not found", err.Error())
		return
	}
	db := out.Database
	cfg.Label = types.StringValue(db.Label)
	cfg.Engine = types.StringValue(db.Engine)
	cfg.Version = types.StringValue(db.Version)
	cfg.Status = types.StringValue(db.Status)
	cfg.VCPU = types.Int64Value(db.VCPU)
	cfg.RAMGb = types.Float64Value(db.RAMGb)
	cfg.DiskGb = types.Int64Value(db.DiskGb)
	cfg.MonthlyPrice = types.Float64Value(db.MonthlyPrice)
	cfg.Currency = types.StringValue(db.Currency)
	cfg.AutoBackup = types.BoolValue(db.AutoBackup)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &databaseDataSource{}
