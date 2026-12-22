package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type volumeDataSource struct{ client *Client }

func NewVolumeDataSource() datasource.DataSource { return &volumeDataSource{} }

type volumeDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	SizeGb       types.Int64   `tfsdk:"size_gb"`
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	AttachedTo   types.String  `tfsdk:"attached_to"`
	Device       types.String  `tfsdk:"device"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
}

func (d *volumeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_volume"
}

func (d *volumeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **block volume** by its ID — use it to reference the volume or inspect one before an import.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Required: true, MarkdownDescription: "Volume ID (uuid)."},
			"name":          schema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
			"size_gb":       schema.Int64Attribute{Computed: true, MarkdownDescription: "Size in GB."},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"region":        schema.StringAttribute{Computed: true, MarkdownDescription: "Region."},
			"attached_to":   schema.StringAttribute{Computed: true, MarkdownDescription: "Uuid of the server it is attached to (empty if free)."},
			"device":        schema.StringAttribute{Computed: true, MarkdownDescription: "Guest device path when attached (e.g. `/dev/vdb`)."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
		},
	}
}

func (d *volumeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *volumeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg volumeDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var out volumeEnvelope
	if err := d.client.Get(ctx, "/volumes/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Volume not found", err.Error())
		return
	}
	v := out.Volume
	cfg.Name = types.StringValue(v.Name)
	cfg.SizeGb = types.Int64Value(v.SizeGb)
	cfg.Status = types.StringValue(v.Status)
	cfg.Region = types.StringValue(v.Region)
	cfg.AttachedTo = types.StringValue(v.AttachedTo)
	cfg.Device = types.StringValue(v.Device)
	cfg.MonthlyPrice = types.Float64Value(v.MonthlyPrice)
	cfg.Currency = types.StringValue(v.Currency)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &volumeDataSource{}
