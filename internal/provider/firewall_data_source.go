package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type firewallDataSource struct{ client *Client }

func NewFirewallDataSource() datasource.DataSource { return &firewallDataSource{} }

type firewallDSModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Description types.String `tfsdk:"description"`
}

func (d *firewallDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall"
}

func (d *firewallDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **firewall** by its ID — use it to reference the firewall or inspect one before an import. (Rules are managed on the `tres_firewall` resource.)",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Required: true, MarkdownDescription: "Firewall ID (uuid)."},
			"name":        schema.StringAttribute{Computed: true, MarkdownDescription: "Name."},
			"description": schema.StringAttribute{Computed: true, MarkdownDescription: "Description."},
		},
	}
}

func (d *firewallDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *firewallDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg firewallDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out firewallEnvelope
	if err := d.client.Get(ctx, "/firewalls/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Firewall not found", err.Error())
		return
	}
	f := out.Firewall
	cfg.Name = types.StringValue(f.Name)
	cfg.Description = types.StringValue(f.Description)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &firewallDataSource{}
