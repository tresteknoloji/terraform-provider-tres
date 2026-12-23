package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type networkDataSource struct{ client *Client }

func NewNetworkDataSource() datasource.DataSource { return &networkDataSource{} }

type networkDSModel struct {
	ID      types.String `tfsdk:"id"`
	Name    types.String `tfsdk:"name"`
	CIDR    types.String `tfsdk:"cidr"`
	Status  types.String `tfsdk:"status"`
	Servers types.List   `tfsdk:"servers"`
}

func (d *networkDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_network"
}

func (d *networkDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **private network (VPC)** by its ID — use it to reference a network or inspect one before an import.",
		Attributes: map[string]schema.Attribute{
			"id":     schema.StringAttribute{Required: true, MarkdownDescription: "Network ID (uuid)."},
			"name":   schema.StringAttribute{Computed: true, MarkdownDescription: "Network name."},
			"cidr":   schema.StringAttribute{Computed: true, MarkdownDescription: "CIDR block (e.g. `10.0.0.0/16`)."},
			"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"servers": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Servers attached to the network. `<id>/<server_id>` is the `terraform import` ID of their `tres_network_attachment`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"server_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Server ID (uuid)."},
					"name":      schema.StringAttribute{Computed: true, MarkdownDescription: "Server name."},
					"ip":        schema.StringAttribute{Computed: true, MarkdownDescription: "The server's private IPv4 address in the network."},
					"status":    schema.StringAttribute{Computed: true, MarkdownDescription: "Attachment status."},
				}},
			},
		},
	}
}

func (d *networkDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *networkDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg networkDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out networkEnvelope
	if err := d.client.Get(ctx, "/networks/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Network not found", err.Error())
		return
	}
	n := out.Network
	cfg.Name = types.StringValue(n.Name)
	cfg.CIDR = types.StringValue(n.CIDR)
	cfg.Status = types.StringValue(n.Status)
	var diags diag.Diagnostics
	cfg.Servers, diags = networkServersValue(n.Servers)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &networkDataSource{}
