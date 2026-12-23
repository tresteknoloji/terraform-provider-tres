package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type serverDataSource struct{ client *Client }

func NewServerDataSource() datasource.DataSource { return &serverDataSource{} }

type serverDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	Image        types.String  `tfsdk:"image"`
	VCPU         types.Int64   `tfsdk:"vcpu"`
	RAMGb        types.Float64 `tfsdk:"ram_gb"`
	DiskGb       types.Int64   `tfsdk:"disk_gb"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	FirewallID   types.String  `tfsdk:"firewall_id"`
	Networks     types.List    `tfsdk:"networks"`
}

func (d *serverDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_server"
}

func (d *serverDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **cloud server** by its ID (uuid) — use it to reference servers created outside Terraform, or to inspect one before running `terraform import`.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Required: true, MarkdownDescription: "Server ID (uuid)."},
			"name":          schema.StringAttribute{Computed: true, MarkdownDescription: "Server name (hostname)."},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status (`running`, `provisioning`, …)."},
			"region":        schema.StringAttribute{Computed: true, MarkdownDescription: "Region."},
			"image":         schema.StringAttribute{Computed: true, MarkdownDescription: "Operating-system slug."},
			"vcpu":          schema.Int64Attribute{Computed: true, MarkdownDescription: "Number of vCPUs."},
			"ram_gb":        schema.Float64Attribute{Computed: true, MarkdownDescription: "Memory (GB)."},
			"disk_gb":       schema.Int64Attribute{Computed: true, MarkdownDescription: "Disk size (GB)."},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Primary IPv4 address."},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "IPv6 address."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
			"firewall_id":   schema.StringAttribute{Computed: true, MarkdownDescription: "ID of the firewall applied to the server (null = none)."},
			"networks": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Private networks the server is attached to.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":     schema.StringAttribute{Computed: true, MarkdownDescription: "Network ID (uuid)."},
					"name":   schema.StringAttribute{Computed: true, MarkdownDescription: "Network name."},
					"ip":     schema.StringAttribute{Computed: true, MarkdownDescription: "The server's private IPv4 address in the network."},
					"status": schema.StringAttribute{Computed: true, MarkdownDescription: "Attachment status."},
				}},
			},
		},
	}
}

func (d *serverDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *serverDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg serverDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out serverEnvelope
	if err := d.client.Get(ctx, "/servers/"+cfg.ID.ValueString(), &out); err != nil {
		resp.Diagnostics.AddError("Server not found", err.Error())
		return
	}
	s := out.Server
	cfg.Name = types.StringValue(s.Name)
	cfg.Status = types.StringValue(s.Status)
	cfg.Region = types.StringValue(s.Region)
	cfg.Image = types.StringValue(s.Image)
	cfg.VCPU = types.Int64Value(s.VCPU)
	cfg.RAMGb = types.Float64Value(s.RAMGb)
	cfg.DiskGb = types.Int64Value(s.DiskGb)
	cfg.IPv4Address = types.StringValue(s.PrimaryIP)
	cfg.IPv6Address = types.StringValue(s.IPv6)
	cfg.MonthlyPrice = types.Float64Value(s.MonthlyPrice)
	cfg.FirewallID = refIDValue(types.StringNull(), s.FirewallID)
	var diags diag.Diagnostics
	cfg.Networks, diags = serverNetworksValue(s.Networks)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var _ datasource.DataSource = &serverDataSource{}
