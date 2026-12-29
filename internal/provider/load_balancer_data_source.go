package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ---------------------------------------------------------------------------------------------
// data "tres_load_balancer"
// ---------------------------------------------------------------------------------------------

type loadBalancerDataSource struct{ client *Client }

func NewLoadBalancerDataSource() datasource.DataSource { return &loadBalancerDataSource{} }

type loadBalancerDSModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Type         types.String  `tfsdk:"load_balancer_type"`
	Algorithm    types.String  `tfsdk:"algorithm"`
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	ProjectID    types.Int64   `tfsdk:"project_id"`
	FirewallID   types.String  `tfsdk:"firewall_id"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	TrafficTb    types.Float64 `tfsdk:"traffic_tb"`
	Created      types.String  `tfsdk:"created"`
	Listeners    types.List    `tfsdk:"listeners"`
	Targets      types.List    `tfsdk:"targets"`
	Certificates types.List    `tfsdk:"certificates"`
	DefaultGroup types.String  `tfsdk:"default_target_group_id"`
	TargetGroups types.List    `tfsdk:"target_groups"`
	Rules        types.List    `tfsdk:"rules"`
}

var (
	lbListenerObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.StringType, "listener_id": types.Int64Type, "protocol": types.StringType, "port": types.Int64Type,
		"target_port": types.Int64Type, "certificate_id": types.StringType, "redirect_https": types.BoolType,
		"sticky": types.BoolType, "health_check": types.StringType, "target_group_id": types.StringType,
	}}
	lbTargetObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.StringType, "target_id": types.Int64Type, "type": types.StringType, "target": types.StringType,
		"port": types.Int64Type, "weight": types.Int64Type, "target_group_id": types.StringType,
	}}
	lbTargetGroupObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.StringType, "target_group_id": types.StringType, "name": types.StringType, "is_default": types.BoolType,
		"port": types.Int64Type, "health_mode": types.StringType, "health_path": types.StringType, "health_expect": types.StringType,
	}}
	lbRuleObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.StringType, "rule_id": types.StringType, "listener_id": types.Int64Type, "priority": types.Int64Type,
		"host": types.StringType, "path": types.StringType, "target_group_id": types.StringType,
	}}
	lbCertificateObjType = types.ObjectType{AttrTypes: map[string]attr.Type{
		"id": types.StringType, "certificate_id": types.StringType, "name": types.StringType,
		"domains": types.ListType{ElemType: types.StringType}, "expires_at": types.StringType,
	}}
)

func (d *loadBalancerDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer"
}

func (d *loadBalancerDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Reads an existing **load balancer** by its ID, with its listeners, targets, certificates, target groups and rules - to reference one, or to find the IDs for `terraform import` of its sub-resources.",
		Attributes: map[string]schema.Attribute{
			"id":                 schema.StringAttribute{Required: true, MarkdownDescription: "Load balancer ID (uuid)."},
			"name":               schema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
			"load_balancer_type": schema.StringAttribute{Computed: true, MarkdownDescription: "Plan name."},
			"algorithm":          schema.StringAttribute{Computed: true, MarkdownDescription: "Balancing algorithm."},
			"status":             schema.StringAttribute{Computed: true, MarkdownDescription: "Status."},
			"region":             schema.StringAttribute{Computed: true, MarkdownDescription: "Region."},
			"ipv4_address":       schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv4 address."},
			"ipv6_address":       schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv6 address."},
			"project_id":         schema.Int64Attribute{Computed: true, MarkdownDescription: "Project ID."},
			"firewall_id":        schema.StringAttribute{Computed: true, MarkdownDescription: "ID of the firewall that decides who may reach the listener ports (null = the listener ports are open to everyone)."},
			"monthly_price":      schema.Float64Attribute{Computed: true, MarkdownDescription: "Flat monthly price."},
			"currency":           schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
			"traffic_tb":         schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic (TB per month)."},
			"created":            schema.StringAttribute{Computed: true, MarkdownDescription: "Creation timestamp."},
			"listeners": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Listeners. `id` is the `terraform import` ID of `tres_load_balancer_listener`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<listener_id>`."},
					"listener_id":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Listener ID."},
					"protocol":        schema.StringAttribute{Computed: true, MarkdownDescription: "`tcp`, `http` or `https`."},
					"port":            schema.Int64Attribute{Computed: true, MarkdownDescription: "Public port."},
					"target_port":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Port on the targets (null = same as `port`)."},
					"certificate_id":  schema.StringAttribute{Computed: true, MarkdownDescription: "TLS certificate (https)."},
					"redirect_https":  schema.BoolAttribute{Computed: true, MarkdownDescription: "HTTP → HTTPS redirect."},
					"sticky":          schema.BoolAttribute{Computed: true, MarkdownDescription: "Cookie stickiness."},
					"health_check":    schema.StringAttribute{Computed: true, MarkdownDescription: "Health check (description)."},
					"target_group_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Target group that gets the traffic no rule matches (null before version 1.22.0 of the Tres API)."},
				}},
			},
			"targets": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Targets. `id` is the `terraform import` ID of `tres_load_balancer_target`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<target_id>`."},
					"target_id":       schema.Int64Attribute{Computed: true, MarkdownDescription: "Target ID."},
					"type":            schema.StringAttribute{Computed: true, MarkdownDescription: "`server` or `ip`."},
					"target":          schema.StringAttribute{Computed: true, MarkdownDescription: "Server ID or IP address."},
					"port":            schema.Int64Attribute{Computed: true, MarkdownDescription: "Port (null = listener default)."},
					"weight":          schema.Int64Attribute{Computed: true, MarkdownDescription: "Weight."},
					"target_group_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Target group of the target (null before version 1.22.0 of the Tres API)."},
				}},
			},
			"certificates": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "TLS certificates. `id` is the `terraform import` ID of `tres_load_balancer_certificate`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":             schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<certificate_id>`."},
					"certificate_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Certificate ID (uuid)."},
					"name":           schema.StringAttribute{Computed: true, MarkdownDescription: "Display name."},
					"domains":        schema.ListAttribute{Computed: true, ElementType: types.StringType, MarkdownDescription: "Domains covered."},
					"expires_at":     schema.StringAttribute{Computed: true, MarkdownDescription: "Expiry timestamp."},
				}},
			},
			"default_target_group_id": schema.StringAttribute{Computed: true, MarkdownDescription: "ID of the default target group (null before version 1.22.0 of the Tres API)."},
			"target_groups": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Target groups, the default group included. `id` is the `terraform import` ID of `tres_load_balancer_target_group`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<target_group_id>`."},
					"target_group_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Target group ID (uuid)."},
					"name":            schema.StringAttribute{Computed: true, MarkdownDescription: "Name."},
					"is_default":      schema.BoolAttribute{Computed: true, MarkdownDescription: "`true` for the default group."},
					"port":            schema.Int64Attribute{Computed: true, MarkdownDescription: "Port on the group's targets (null = the listener's target port)."},
					"health_mode":     schema.StringAttribute{Computed: true, MarkdownDescription: "`inherit`, `tcp`, `http` or `none`."},
					"health_path":     schema.StringAttribute{Computed: true, MarkdownDescription: "Path of the HTTP health check."},
					"health_expect":   schema.StringAttribute{Computed: true, MarkdownDescription: "Accepted status codes of the HTTP health check (null = 2xx or 3xx)."},
				}},
			},
			"rules": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Rules of all listeners, in priority order per listener. `id` is the `terraform import` ID of `tres_load_balancer_rule`.",
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"id":              schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<rule_id>`."},
					"rule_id":         schema.StringAttribute{Computed: true, MarkdownDescription: "Rule ID (uuid)."},
					"listener_id":     schema.Int64Attribute{Computed: true, MarkdownDescription: "Listener ID."},
					"priority":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Priority (lowest first)."},
					"host":            schema.StringAttribute{Computed: true, MarkdownDescription: "Domain (null = any)."},
					"path":            schema.StringAttribute{Computed: true, MarkdownDescription: "Path prefix (null = any)."},
					"target_group_id": schema.StringAttribute{Computed: true, MarkdownDescription: "Target group that gets the matching traffic."},
				}},
			},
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
	lb, err := getLoadBalancer(ctx, d.client, cfg.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Load balancer not found", err.Error())
		return
	}
	cfg.Name = types.StringValue(lb.Label)
	cfg.Type = types.StringValue(lb.Plan)
	cfg.Algorithm = types.StringValue(lb.Algorithm)
	cfg.Status = types.StringValue(lb.Status)
	cfg.Region = types.StringValue(lb.Region)
	cfg.IPv4Address = types.StringValue(lb.IPv4)
	cfg.IPv6Address = types.StringValue(lb.IPv6)
	cfg.ProjectID = int64PtrValue(lb.ProjectID)
	cfg.FirewallID = refIDValue(types.StringNull(), lb.FirewallID)
	cfg.MonthlyPrice = float64PtrValue(lb.MonthlyPrice)
	cfg.Currency = types.StringValue(lb.Currency)
	cfg.TrafficTb = float64PtrValue(lb.TrafficTb)
	cfg.Created = types.StringValue(lb.Created)

	var diags diag.Diagnostics
	cfg.Listeners, diags = lbListenersValue(lb)
	resp.Diagnostics.Append(diags...)
	cfg.Targets, diags = lbTargetsValue(lb)
	resp.Diagnostics.Append(diags...)
	cfg.Certificates, diags = lbCertificatesValue(ctx, lb)
	resp.Diagnostics.Append(diags...)
	cfg.DefaultGroup = stringOrNull(lb.defaultTargetGroupID())
	cfg.TargetGroups, diags = lbTargetGroupsValue(lb)
	resp.Diagnostics.Append(diags...)
	cfg.Rules, diags = lbRulesValue(lb)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

func lbListenersValue(lb loadBalancerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(lb.Listeners))
	for _, l := range lb.Listeners {
		obj, d := types.ObjectValue(lbListenerObjType.AttrTypes, map[string]attr.Value{
			"id":              types.StringValue(joinID(lb.ID, i64(l.ID))),
			"listener_id":     types.Int64Value(l.ID),
			"protocol":        types.StringValue(l.Protocol),
			"port":            types.Int64Value(l.Port),
			"target_port":     int64PtrValue(l.TargetPort),
			"certificate_id":  stringOrNull(l.TLSCertificate),
			"redirect_https":  types.BoolValue(l.RedirectHTTPS),
			"sticky":          types.BoolValue(l.Sticky),
			"health_check":    types.StringValue(l.HealthCheck),
			"target_group_id": stringOrNull(l.TargetGroupID),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(lbListenerObjType, items)
	diags.Append(d...)
	return list, diags
}

func lbTargetsValue(lb loadBalancerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(lb.Targets))
	for _, t := range lb.Targets {
		obj, d := types.ObjectValue(lbTargetObjType.AttrTypes, map[string]attr.Value{
			"id":              types.StringValue(joinID(lb.ID, i64(t.ID))),
			"target_id":       types.Int64Value(t.ID),
			"type":            types.StringValue(t.Type),
			"target":          types.StringValue(t.Target),
			"port":            int64PtrValue(t.Port),
			"weight":          types.Int64Value(t.Weight),
			"target_group_id": stringOrNull(t.TargetGroupID),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(lbTargetObjType, items)
	diags.Append(d...)
	return list, diags
}

func lbCertificatesValue(ctx context.Context, lb loadBalancerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(lb.Certificates))
	for _, c := range lb.Certificates {
		domains := c.Domains
		if domains == nil {
			domains = []string{}
		}
		dl, d := types.ListValueFrom(ctx, types.StringType, domains)
		diags.Append(d...)
		obj, d := types.ObjectValue(lbCertificateObjType.AttrTypes, map[string]attr.Value{
			"id":             types.StringValue(joinID(lb.ID, c.ID)),
			"certificate_id": types.StringValue(c.ID),
			"name":           types.StringValue(c.Name),
			"domains":        dl,
			"expires_at":     types.StringValue(c.ExpiresAt),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(lbCertificateObjType, items)
	diags.Append(d...)
	return list, diags
}

func lbTargetGroupsValue(lb loadBalancerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := make([]attr.Value, 0, len(lb.TargetGroups))
	for _, g := range lb.TargetGroups {
		mode := g.HealthMode
		if mode == "" {
			mode = "inherit"
		}
		obj, d := types.ObjectValue(lbTargetGroupObjType.AttrTypes, map[string]attr.Value{
			"id":              types.StringValue(joinID(lb.ID, g.ID)),
			"target_group_id": types.StringValue(g.ID),
			"name":            types.StringValue(g.Name),
			"is_default":      types.BoolValue(g.IsDefault),
			"port":            int64PtrValue(g.Port),
			"health_mode":     types.StringValue(mode),
			"health_path":     stringPtrOrNull(g.HealthPath),
			"health_expect":   stringPtrOrNull(g.HealthExpect),
		})
		diags.Append(d...)
		items = append(items, obj)
	}
	list, d := types.ListValue(lbTargetGroupObjType, items)
	diags.Append(d...)
	return list, diags
}

func lbRulesValue(lb loadBalancerAPI) (types.List, diag.Diagnostics) {
	var diags diag.Diagnostics
	items := []attr.Value{}
	for _, l := range lb.Listeners {
		for _, r := range l.Rules {
			listenerID := r.ListenerID
			if listenerID == 0 {
				listenerID = l.ID
			}
			obj, d := types.ObjectValue(lbRuleObjType.AttrTypes, map[string]attr.Value{
				"id":              types.StringValue(joinID(lb.ID, r.ID)),
				"rule_id":         types.StringValue(r.ID),
				"listener_id":     types.Int64Value(listenerID),
				"priority":        types.Int64Value(r.Priority),
				"host":            stringPtrOrNull(r.Host),
				"path":            stringPtrOrNull(r.Path),
				"target_group_id": stringOrNull(r.TargetGroupID),
			})
			diags.Append(d...)
			items = append(items, obj)
		}
	}
	list, d := types.ListValue(lbRuleObjType, items)
	diags.Append(d...)
	return list, diags
}

// ---------------------------------------------------------------------------------------------
// data "tres_load_balancer_type"
// ---------------------------------------------------------------------------------------------

type loadBalancerTypeDataSource struct{ client *Client }

func NewLoadBalancerTypeDataSource() datasource.DataSource { return &loadBalancerTypeDataSource{} }

type loadBalancerTypeModel struct {
	Name           types.String  `tfsdk:"name"`
	ID             types.Int64   `tfsdk:"id"`
	MaxConnections types.Int64   `tfsdk:"max_connections"`
	ThroughputMbit types.Int64   `tfsdk:"throughput_mbit"`
	MaxTargets     types.Int64   `tfsdk:"max_targets"`
	VCPU           types.Int64   `tfsdk:"vcpu"`
	RAMGb          types.Float64 `tfsdk:"ram_gb"`
	TrafficTb      types.Float64 `tfsdk:"traffic_tb"`
	MonthlyPrice   types.Float64 `tfsdk:"monthly_price"`
	Currency       types.String  `tfsdk:"currency"`
	MaxRules       types.Int64   `tfsdk:"max_rules"`
	MaxCerts       types.Int64   `tfsdk:"max_certificates"`
}

func (d *loadBalancerTypeDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_type"
}

func (d *loadBalancerTypeDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A load balancer plan - looked up by name, returns its limits and flat monthly price (for `tres_load_balancer.load_balancer_type`).",
		Attributes: map[string]schema.Attribute{
			"name":             schema.StringAttribute{Required: true, MarkdownDescription: "Plan name, e.g. `LB-1` (case-insensitive)."},
			"id":               schema.Int64Attribute{Computed: true, MarkdownDescription: "Plan ID."},
			"max_connections":  schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum concurrent connections."},
			"throughput_mbit":  schema.Int64Attribute{Computed: true, MarkdownDescription: "Throughput (Mbit/s)."},
			"max_targets":      schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum number of targets (0 = unlimited). From version 1.22.0 of the Tres API it counts distinct servers and IP addresses: the same server in several target groups, or on several ports, counts once."},
			"vcpu":             schema.Int64Attribute{Computed: true, MarkdownDescription: "vCPUs."},
			"ram_gb":           schema.Float64Attribute{Computed: true, MarkdownDescription: "Memory (GB)."},
			"traffic_tb":       schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic (TB per month)."},
			"monthly_price":    schema.Float64Attribute{Computed: true, MarkdownDescription: "Flat monthly price."},
			"currency":         schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
			"max_rules":        schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum number of listener rules per load balancer (0 = unlimited; null before version 1.22.0 of the Tres API)."},
			"max_certificates": schema.Int64Attribute{Computed: true, MarkdownDescription: "Maximum number of TLS certificates per load balancer (0 = unlimited; null before version 1.22.0 of the Tres API)."},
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
	var cfg loadBalancerTypeModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	t, err := lookupLoadBalancerType(ctx, d.client, cfg.Name.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Load balancer type not found", err.Error())
		return
	}
	cfg.ID = types.Int64Value(t.ID)
	cfg.MaxConnections = types.Int64Value(t.MaxConnections)
	cfg.ThroughputMbit = types.Int64Value(t.ThroughputMbit)
	cfg.MaxTargets = types.Int64Value(t.MaxTargets)
	cfg.VCPU = types.Int64Value(t.VCPU)
	cfg.RAMGb = types.Float64Value(t.RAMGb)
	cfg.TrafficTb = types.Float64Value(t.TrafficTb)
	cfg.MonthlyPrice = types.Float64Value(t.MonthlyPrice)
	cfg.Currency = types.StringValue(t.Currency)
	cfg.MaxRules = int64PtrValue(t.MaxRules)
	cfg.MaxCerts = int64PtrValue(t.MaxCertificates)
	resp.Diagnostics.Append(resp.State.Set(ctx, cfg)...)
}

var (
	_ datasource.DataSource = &loadBalancerDataSource{}
	_ datasource.DataSource = &loadBalancerTypeDataSource{}
)
