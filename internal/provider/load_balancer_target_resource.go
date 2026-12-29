package provider

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type lbTargetResource struct{ client *Client }

func NewLoadBalancerTargetResource() resource.Resource { return &lbTargetResource{} }

type lbTargetModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	ServerID       types.String `tfsdk:"server_id"`
	IP             types.String `tfsdk:"ip"`
	Port           types.Int64  `tfsdk:"port"`
	Weight         types.Int64  `tfsdk:"weight"`
	Type           types.String `tfsdk:"type"`
	TargetGroupID  types.String `tfsdk:"target_group_id"`
}

func (r *lbTargetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_target"
}

func (r *lbTargetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	replInt := []planmodifier.Int64{int64planmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **target** (backend) of a `tres_load_balancer` - one of your servers (`server_id`) or an IP address (`ip`) in one of its target groups (the default group unless `target_group_id` is set). A listener spreads its traffic over the targets of its target group; rules send matching traffic to other groups. The plan's target limit counts distinct servers and IP addresses: the same server in several groups, or on several ports, counts once. Targets have no in-place updates: changing any argument replaces the target.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<load_balancer_id>/<target_id>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"load_balancer_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the `tres_load_balancer`.",
				PlanModifiers:       replStr,
			},
			"server_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "One of your servers (`tres_server.<name>.id`); traffic goes to its primary IP. Exactly one of `server_id` and `ip`.",
				PlanModifiers:       replStr,
			},
			"ip": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "A single IPv4 or IPv6 address (no port, CIDR or hostname). Exactly one of `server_id` and `ip`.",
				PlanModifiers:       replStr,
				Validators:          []validator.String{ipAddressValidator{}},
			},
			"port": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Port on the target. Defaults to the listener's `target_port` (or its `port`).",
				PlanModifiers:       replInt,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
			},
			"weight": schema.Int64Attribute{
				Optional: true, Computed: true, Default: int64default.StaticInt64(1),
				MarkdownDescription: "Relative weight, 1-256 (default `1`).",
				PlanModifiers:       replInt,
				Validators:          []validator.Int64{int64validator.Between(1, 256)},
			},
			"type": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`server` or `ip`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"target_group_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Target group of the target - `tres_load_balancer_target_group.<name>.target_group_id`. Left out: the load balancer's default target group. Changing it replaces the target. Needs version 1.22.0 of the Tres API.",
				PlanModifiers:       replStr,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
		},
	}
}

func (r *lbTargetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(path.MatchRoot("server_id"), path.MatchRoot("ip")),
	}
}

func (r *lbTargetResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *lbTargetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()

	kind, ref := "ip", plan.IP.ValueString()
	if known(plan.ServerID) {
		kind, ref = "server", plan.ServerID.ValueString()
	}

	// IDs that exist before the create - the new target is the one that was not there.
	before := map[int64]bool{}
	if lb, err := getLoadBalancer(ctx, r.client, lbID); err == nil {
		for _, t := range lb.Targets {
			before[t.ID] = true
		}
	} else {
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}

	body := map[string]any{"type": kind, "target": ref, "weight": plan.Weight.ValueInt64()}
	if known(plan.Port) {
		body["port"] = plan.Port.ValueInt64()
	}
	if known(plan.TargetGroupID) {
		body["target_group_id"] = plan.TargetGroupID.ValueString()
	}
	var out loadBalancerEnvelope
	if err := r.client.Post(ctx, "/load-balancers/"+lbID+"/targets", body, &out); err != nil {
		detail := err.Error()
		switch ErrorCode(err) {
		case "invalid_target":
			detail += "\n\nA server target must be one of your own servers (not a managed database / load balancer / cluster node); an ip target must be a single IPv4/IPv6 address."
		case "target_limit_reached":
			detail += "\n\nThe load balancer's plan allows no more targets (distinct servers and IP addresses) - choose a larger load_balancer_type."
		case "duplicate_target":
			detail += "\n\nThis server or IP address is already a target on the same port in this target group."
		case "invalid_target_group":
			detail = targetGroupHint(err)
		}
		resp.Diagnostics.AddError("Target could not be added", detail)
		return
	}

	wantGroup := plan.TargetGroupID.ValueString()
	if !known(plan.TargetGroupID) {
		wantGroup = out.LoadBalancer.defaultTargetGroupID()
	}
	var found *lbTargetAPI
	for i := range out.LoadBalancer.Targets {
		t := &out.LoadBalancer.Targets[i]
		if before[t.ID] || t.Type != kind || t.Target != ref || !portMatches(t.Port, plan.Port) {
			continue
		}
		if t.TargetGroupID != "" && wantGroup != "" && !strings.EqualFold(t.TargetGroupID, wantGroup) {
			continue
		}
		if found == nil || t.ID > found.ID {
			found = t
		}
	}
	if found == nil {
		resp.Diagnostics.AddError("Unexpected API response", "The added target is missing from the load balancer response.")
		return
	}
	plan.ID = types.StringValue(joinID(lbID, strconv.FormatInt(found.ID, 10)))
	applyTarget(&plan, *found, out.LoadBalancer)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbTargetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<target_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, parts[0])
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer target")
		return
	}
	for _, t := range lb.Targets {
		if strconv.FormatInt(t.ID, 10) == parts[1] {
			state.LoadBalancerID = types.StringValue(parts[0])
			applyTarget(&state, t, lb)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx) // removed outside Terraform
}

// Update - every argument forces a replacement; nothing is updated in place.
func (r *lbTargetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lbTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbTargetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<target_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+parts[0]+"/targets/"+parts[1])); err != nil {
		resp.Diagnostics.AddError("Target could not be removed", err.Error())
	}
}

func (r *lbTargetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<load_balancer_id>/<target_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", "The target ID is a number (GET /load-balancers/"+parts[0]+" lists them).")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), parts[0])...)
}

func applyTarget(m *lbTargetModel, t lbTargetAPI, lb loadBalancerAPI) {
	m.Type = types.StringValue(t.Type)
	m.TargetGroupID = targetGroupRefValue(m.TargetGroupID, t.TargetGroupID, lb)
	if t.Type == "server" {
		m.ServerID = types.StringValue(t.Target)
		m.IP = types.StringNull()
	} else {
		m.IP = types.StringValue(t.Target)
		m.ServerID = types.StringNull()
	}
	m.Port = int64PtrValue(t.Port)
	m.Weight = types.Int64Value(t.Weight)
}

func portMatches(api *int64, planned types.Int64) bool {
	if !known(planned) {
		return api == nil
	}
	return api != nil && *api == planned.ValueInt64()
}

// ipAddressValidator - a single IPv4/IPv6 address (what the API accepts for an ip target).
type ipAddressValidator struct{}

func (ipAddressValidator) Description(context.Context) string {
	return "value must be a single IPv4 or IPv6 address"
}
func (v ipAddressValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (ipAddressValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}
	if net.ParseIP(req.ConfigValue.ValueString()) == nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid IP address",
			fmt.Sprintf("%q is not a single IPv4 or IPv6 address (no port, CIDR or hostname).", req.ConfigValue.ValueString()))
	}
}

var (
	_ resource.Resource                     = &lbTargetResource{}
	_ resource.ResourceWithImportState      = &lbTargetResource{}
	_ resource.ResourceWithConfigValidators = &lbTargetResource{}
)
