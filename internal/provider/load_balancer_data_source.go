package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ---- tres_load_balancer ----

type loadBalancerDataSource struct{ client *Client }

func NewLoadBalancerDataSource() datasource.DataSource { return &loadBalancerDataSource{} }

type loadBalancerDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Type         types.String  `tfsdk:"type"`
	Algorithm    types.String  `tfsdk:"algorithm"`
	Status       types.String  `tfsdk:"status"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	TrafficTB    types.Float64 `tfsdk:"traffic_tb"`
}

func (d *loadBalancerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer"
}

func (d *loadBalancerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **load balancer** by its ID — use it to reference the load balancer or inspect one before an import.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Required: true, MarkdownDescription: "Load balancer ID (uuid)."},
			"name":          schema.StringAttribute{Computed: true, MarkdownDescription: "Label."},
			"type":          schema.StringAttribute{Computed: true, MarkdownDescription: "Plan name (e.g. `LB-1`)."},
			"algorithm":     schema.StringAttribute{Computed: true, MarkdownDescription: "Balancing algorithm."},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv4 address."},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv6 address (empty if none)."},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
			"traffic_tb":    schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic in TB."},
		},
	}
}

func (d *loadBalancerDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *loadBalancerDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg loadBalancerDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := getLoadBalancer(d.client, cfg.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}
	cfg.Name = types.StringValue(lb.Label)
	cfg.Type = types.StringValue(lb.Plan)
	cfg.Algorithm = types.StringValue(lb.Algorithm)
	cfg.Status = types.StringValue(lb.Status)
	cfg.IPv4Address = types.StringValue(lb.IPv4)
	cfg.IPv6Address = types.StringValue(lb.IPv6)
	cfg.MonthlyPrice = types.Float64Value(lb.MonthlyPrice)
	cfg.Currency = types.StringValue(lb.Currency)
	cfg.TrafficTB = types.Float64Value(lb.TrafficTB)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

// ---- tres_load_balancer_type ----

type loadBalancerTypeDataSource struct{ client *Client }

func NewLoadBalancerTypeDataSource() datasource.DataSource { return &loadBalancerTypeDataSource{} }

type loadBalancerTypeDSModel struct {
	Name           types.String  `tfsdk:"name"`
	ID             types.Int64   `tfsdk:"id"`
	MaxConnections types.Int64   `tfsdk:"max_connections"`
	ThroughputMbit types.Int64   `tfsdk:"throughput_mbit"`
	MaxTargets     types.Int64   `tfsdk:"max_targets"`
	VCPU           types.Int64   `tfsdk:"vcpu"`
	RAMGb          types.Float64 `tfsdk:"ram_gb"`
	TrafficTB      types.Float64 `tfsdk:"traffic_tb"`
	MonthlyPrice   types.Float64 `tfsdk:"monthly_price"`
	Currency       types.String  `tfsdk:"currency"`
}

func (d *loadBalancerTypeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_type"
}

func (d *loadBalancerTypeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Resolves a **load balancer plan** name (e.g. `LB-1`) to its limits and price (GET `/load-balancer-types`).",
		Attributes: map[string]schema.Attribute{
			"name":            schema.StringAttribute{Required: true, MarkdownDescription: "Plan name (case-insensitive), e.g. `LB-1`."},
			"id":              schema.Int64Attribute{Computed: true, MarkdownDescription: "Plan id."},
			"max_connections": schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum concurrent connections."},
			"throughput_mbit": schema.Int64Attribute{Computed: true, MarkdownDescription: "Throughput in Mbit/s."},
			"max_targets":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum number of targets."},
			"vcpu":            schema.Int64Attribute{Computed: true, MarkdownDescription: "vCPUs."},
			"ram_gb":          schema.Float64Attribute{Computed: true, MarkdownDescription: "Memory in GB."},
			"traffic_tb":      schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic in TB."},
			"monthly_price":   schema.Float64Attribute{Computed: true, MarkdownDescription: "Monthly price."},
			"currency":        schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
		},
	}
}

func (d *loadBalancerTypeDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, _ *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	d.client, _ = req.ProviderData.(*Client)
}

func (d *loadBalancerTypeDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg loadBalancerTypeDSModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	t, err := findLBType(d.client, cfg.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Load balancer type not found", err.Error())
		return
	}
	cfg.Name = types.StringValue(t.Name)
	cfg.ID = types.Int64Value(t.ID)
	cfg.MaxConnections = types.Int64Value(t.MaxConnections)
	cfg.ThroughputMbit = types.Int64Value(t.ThroughputMbit)
	cfg.MaxTargets = types.Int64Value(t.MaxTargets)
	cfg.VCPU = types.Int64Value(t.VCPU)
	cfg.RAMGb = types.Float64Value(t.RAMGb)
	cfg.TrafficTB = types.Float64Value(t.TrafficTB)
	cfg.MonthlyPrice = types.Float64Value(t.MonthlyPrice)
	cfg.Currency = types.StringValue(t.Currency)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var (
	_ datasource.DataSource = &loadBalancerDataSource{}
	_ datasource.DataSource = &loadBalancerTypeDataSource{}
)
