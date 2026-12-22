package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type floatingIPDataSource struct{ client *Client }

func NewFloatingIPDataSource() datasource.DataSource { return &floatingIPDataSource{} }

type floatingIPDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Address      types.String  `tfsdk:"address"`
	Version      types.Int64   `tfsdk:"version"`
	Status       types.String  `tfsdk:"status"`
	AttachedTo   types.String  `tfsdk:"attached_to"`
	RDNS         types.String  `tfsdk:"rdns"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
}

func (d *floatingIPDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_floating_ip"
}

func (d *floatingIPDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **floating IP** by its ID — use it to reference the IP or inspect one before an import.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Required: true, MarkdownDescription: "Floating IP ID."},
			"address":       schema.StringAttribute{Computed: true, MarkdownDescription: "IP address."},
			"version":       schema.Int64Attribute{Computed: true, MarkdownDescription: "IP version (4 or 6)."},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"attached_to":   schema.StringAttribute{Computed: true, MarkdownDescription: "ID of the server it is attached to (empty if unassigned)."},
			"rdns":          schema.StringAttribute{Computed: true, MarkdownDescription: "Reverse DNS (PTR) record."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
		},
	}
}

func (d *floatingIPDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *floatingIPDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg floatingIPDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out floatingIPEnvelope
	if err := d.client.Get(ctx, "/floating-ips/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Floating IP not found", err.Error())
		return
	}
	f := out.FloatingIP
	cfg.Address = types.StringValue(f.Address)
	cfg.Version = types.Int64Value(f.Version)
	cfg.Status = types.StringValue(f.Status)
	cfg.AttachedTo = types.StringValue(f.AttachedTo)
	cfg.RDNS = types.StringValue(f.RDNS)
	cfg.MonthlyPrice = types.Float64Value(f.MonthlyPrice)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &floatingIPDataSource{}
