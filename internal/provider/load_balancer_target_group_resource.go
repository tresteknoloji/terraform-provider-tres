package provider

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The API's own patterns for the HTTP health check of a group (they are written into the load
// balancer's configuration, so the API rejects anything else).
var (
	lbHealthPathRe   = regexp.MustCompile(`^/[A-Za-z0-9\-._~!$&()*+,;=:@%/?]{0,254}$`)
	lbHealthExpectRe = regexp.MustCompile(`^[1-5][0-9]{2}(-[1-5][0-9]{2})?(,[1-5][0-9]{2}(-[1-5][0-9]{2})?){0,9}$`)
	lbGroupNameRe    = regexp.MustCompile(`^\S(.*\S)?$`)
)

type lbTargetGroupResource struct{ client *Client }

func NewLoadBalancerTargetGroupResource() resource.Resource { return &lbTargetGroupResource{} }

type lbTargetGroupModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	TargetGroupID  types.String `tfsdk:"target_group_id"`
	Name           types.String `tfsdk:"name"`
	Port           types.Int64  `tfsdk:"port"`
	HealthMode     types.String `tfsdk:"health_mode"`
	HealthPath     types.String `tfsdk:"health_path"`
	HealthExpect   types.String `tfsdk:"health_expect"`
	IsDefault      types.Bool   `tfsdk:"is_default"`
}

type lbTargetGroupEnvelope struct {
	TargetGroup lbTargetGroupAPI `json:"target_group"`
}

func (r *lbTargetGroupResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_target_group"
}

func (r *lbTargetGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **target group** of a `tres_load_balancer` - a set of targets (`tres_load_balancer_target` with `target_group_id`) with its own target port and health check. A listener sends its traffic to one group (`target_group_id` on `tres_load_balancer_listener`), and rules (`tres_load_balancer_rule`) send the traffic for other domains or paths on the same port to other groups. This is how one load balancer serves several services: one listener per service port, each with its own group of servers, or several domains on port 443.\n\n" +
			"Every load balancer also has a **default target group** (`default_target_group_id` of the load balancer): listeners, targets and rules without `target_group_id` belong to it. All arguments except `load_balancer_id` are changed **in place**. Deleting a group also removes its targets, including targets added outside Terraform; a group that a listener or rule still sends traffic to cannot be deleted.\n\n" +
			"**Removing a group and pointing its listeners or rules elsewhere in one apply:** Terraform deletes a removed object before it updates the objects that referred to it, so the group would still be in use. Add `lifecycle { create_before_destroy = true }` to your target groups: Terraform then changes the listeners and rules first and deletes the group afterwards. Without it, apply in two steps (first the listeners and rules, then remove the group). Needs version 1.22.0 of the Tres API.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<load_balancer_id>/<target_group_id>`.",
				PlanModifiers:       keep,
			},
			"load_balancer_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the `tres_load_balancer`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"target_group_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Target group ID (uuid) - use it as `target_group_id` of listeners, targets and rules.",
				PlanModifiers:       keep,
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Name, unique per load balancer (letter case is ignored; the default group is called `default`). Up to 60 characters.",
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 60),
					stringvalidator.RegexMatches(lbGroupNameRe, "must not start or end with a space"),
				},
			},
			"port": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Port on the group's targets. A target's own `port` takes precedence; left out, the listener's `target_port` (or its `port`) is used. Set it when the listeners that use the group listen on another port than the service, e.g. port `443` forwarding to `9200`.",
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
			},
			"health_mode": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("inherit"),
				MarkdownDescription: "Health check of the group's targets: `inherit` (default: the health check of the listener that sends the traffic), `tcp` (a TCP connection), `http` (an HTTP `GET` of `health_path`, expecting `health_expect`) or `none` (no health check: the targets always get traffic).",
				Validators:          []validator.String{stringvalidator.OneOf("inherit", "tcp", "http", "none")},
			},
			"health_path": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "For `health_mode = \"http\"`: the path that is requested, starting with `/` (default `/`).",
				Validators:          []validator.String{stringvalidator.RegexMatches(lbHealthPathRe, "must start with / and contain only URL path and query characters (no spaces or quotes), up to 255 characters")},
			},
			"health_expect": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "For `health_mode = \"http\"`: the status codes that count as healthy, e.g. `200` or `200-299,401` (up to 10 codes or ranges). Left out: any `2xx` or `3xx` answer.",
				Validators:          []validator.String{stringvalidator.RegexMatches(lbHealthExpectRe, "must be HTTP status codes or ranges separated by commas, e.g. 200 or 200-299,401")},
			},
			"is_default": schema.BoolAttribute{
				Computed:            true,
				MarkdownDescription: "`true` for the load balancer's default target group. It can only come under Terraform through `terraform import`; it cannot be deleted, so destroying it only removes it from the Terraform state.",
				PlanModifiers:       []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *lbTargetGroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg lbTargetGroupModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.HealthMode.IsUnknown() {
		return
	}
	if cfg.HealthMode.ValueString() == "http" { // null = "inherit"
		return
	}
	for _, a := range []struct {
		name string
		v    types.String
	}{{"health_path", cfg.HealthPath}, {"health_expect", cfg.HealthExpect}} {
		if known(a.v) {
			resp.Diagnostics.AddAttributeError(path.Root(a.name), "HTTP health check setting not used",
				a.name+" only applies to health_mode = \"http\".")
		}
	}
}

func (r *lbTargetGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *lbTargetGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbTargetGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()

	var out lbTargetGroupEnvelope
	if err := r.client.Post(ctx, "/load-balancers/"+lbID+"/target-groups", targetGroupBody(plan), &out); err != nil {
		resp.Diagnostics.AddError("Target group could not be created", targetGroupErrorDetail(err))
		return
	}
	plan.ID = types.StringValue(joinID(lbID, out.TargetGroup.ID))
	applyTargetGroup(&plan, out.TargetGroup)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbTargetGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbTargetGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<target_group_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, parts[0])
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer target group")
		return
	}
	for _, g := range lb.TargetGroups {
		if strings.EqualFold(g.ID, parts[1]) {
			state.LoadBalancerID = types.StringValue(parts[0])
			applyTargetGroup(&state, g)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx) // deleted outside Terraform
}

// Update - every argument except load_balancer_id changes in place (PUT /load-balancers/{id}/target-groups/
// {target_group_id}). All of them are sent: the API applies health_path and health_expect together with
// health_mode only.
func (r *lbTargetGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state lbTargetGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<target_group_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	var out lbTargetGroupEnvelope
	if err := r.client.Put(ctx, "/load-balancers/"+parts[0]+"/target-groups/"+parts[1], targetGroupBody(plan), &out); err != nil {
		resp.Diagnostics.AddError("Target group could not be updated", targetGroupErrorDetail(err))
		return
	}
	applyTargetGroup(&plan, out.TargetGroup)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbTargetGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbTargetGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<target_group_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	err = ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+parts[0]+"/target-groups/"+parts[1]))
	switch {
	case err == nil:
	case ErrorCode(err) == "default_target_group":
		resp.Diagnostics.AddWarning("Default target group kept",
			"The default target group of a load balancer cannot be deleted. It was removed from the Terraform state only; it is deleted together with the load balancer.")
	case ErrorCode(err) == "target_group_in_use":
		resp.Diagnostics.AddError("Target group could not be deleted", err.Error()+
			"\n\nA listener or rule still sends traffic to this group. If this apply also points it to another group: Terraform deletes the group first - add lifecycle { create_before_destroy = true } to the target group (then the listeners and rules are changed before the group is deleted), or apply in two steps. Otherwise it may be a listener or rule created outside Terraform (in the panel or through the API): point it to another group, or remove it, first.")
	default:
		resp.Diagnostics.AddError("Target group could not be deleted", err.Error())
	}
}

func (r *lbTargetGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<load_balancer_id>/<target_group_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), parts[0])...)
}

// targetGroupBody - the group's settings for POST and PUT (a null port or health setting clears it).
func targetGroupBody(m lbTargetGroupModel) map[string]any {
	body := map[string]any{
		"name":          m.Name.ValueString(),
		"port":          nil,
		"health_mode":   m.HealthMode.ValueString(),
		"health_path":   nil,
		"health_expect": nil,
	}
	if known(m.Port) {
		body["port"] = m.Port.ValueInt64()
	}
	if known(m.HealthPath) {
		body["health_path"] = m.HealthPath.ValueString()
	}
	if known(m.HealthExpect) {
		body["health_expect"] = m.HealthExpect.ValueString()
	}
	return body
}

func targetGroupErrorDetail(err error) string {
	detail := err.Error()
	switch ErrorCode(err) {
	case "target_group_name_taken":
		detail += "\n\nAnother target group of this load balancer already has this name (letter case is ignored; the default group is called \"default\")."
	case "target_group_limit_reached":
		detail += "\n\nThe load balancer has reached its limit of target groups."
	}
	return detail
}

// applyTargetGroup - the API's view of the group. health_path: the API reports "/" for an http check
// without a path - kept null while the configuration leaves it out.
func applyTargetGroup(m *lbTargetGroupModel, g lbTargetGroupAPI) {
	m.TargetGroupID = types.StringValue(g.ID)
	m.Name = types.StringValue(g.Name)
	m.Port = int64PtrValue(g.Port)
	mode := g.HealthMode
	if mode == "" {
		mode = "inherit"
	}
	m.HealthMode = types.StringValue(mode)
	switch {
	case g.HealthPath == nil || *g.HealthPath == "":
		m.HealthPath = types.StringNull()
	case *g.HealthPath == "/" && !known(m.HealthPath):
		m.HealthPath = types.StringNull()
	default:
		m.HealthPath = types.StringValue(*g.HealthPath)
	}
	if g.HealthExpect == nil || *g.HealthExpect == "" {
		m.HealthExpect = types.StringNull()
	} else {
		m.HealthExpect = types.StringValue(*g.HealthExpect)
	}
	m.IsDefault = types.BoolValue(g.IsDefault)
}

var (
	_ resource.Resource                   = &lbTargetGroupResource{}
	_ resource.ResourceWithImportState    = &lbTargetGroupResource{}
	_ resource.ResourceWithValidateConfig = &lbTargetGroupResource{}
)
