package provider

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The forms the API stores (it lower-cases a host and drops a trailing dot; Terraform needs the stored
// form in the configuration, so other spellings are rejected at plan time).
var (
	lbRuleHostRe = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	lbRulePathRe = regexp.MustCompile(`^/[A-Za-z0-9._~%/-]{1,199}$`)
	lbHasLetter  = regexp.MustCompile(`[a-z]`)
)

type lbRuleResource struct{ client *Client }

func NewLoadBalancerRuleResource() resource.Resource { return &lbRuleResource{} }

type lbRuleModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	RuleID         types.String `tfsdk:"rule_id"`
	ListenerID     types.Int64  `tfsdk:"listener_id"`
	TargetGroupID  types.String `tfsdk:"target_group_id"`
	Host           types.String `tfsdk:"host"`
	Path           types.String `tfsdk:"path"`
	Priority       types.Int64  `tfsdk:"priority"`
}

type lbRuleEnvelope struct {
	Rule lbRuleAPI `json:"rule"`
}

func (r *lbRuleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_rule"
}

func (r *lbRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **rule** on a `tres_load_balancer_listener`: traffic for a domain (`host`) and / or a path prefix (`path`) goes to another target group than the listener's own. This is how one port serves several services, e.g. `es.example.com` and `kibana.example.com` on 443 with different backends.\n\n" +
			"On `http` and `https` listeners a rule matches the request's `Host` header and / or its path. On an `https` listener every certificate of the load balancer is offered by SNI, so each domain gets its own certificate. On `tcp` listeners a rule matches the TLS SNI name only (no `path`): the encrypted traffic passes through to the targets unchanged, the certificate stays on your servers, and connections without TLS go to the listener's own group after 5 seconds. Rules are checked in `priority` order (lowest first); the first match wins and traffic no rule matches goes to the listener's target group.\n\n" +
			"`target_group_id`, `host`, `path` and `priority` are changed **in place**. Needs version 1.22.0 of the Tres API.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<load_balancer_id>/<rule_id>`.",
				PlanModifiers:       keep,
			},
			"load_balancer_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the `tres_load_balancer`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"rule_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Rule ID (uuid).",
				PlanModifiers:       keep,
			},
			"listener_id": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Listener the rule belongs to - `tres_load_balancer_listener.<name>.listener_id`. Changing it replaces the rule.",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"target_group_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Target group that gets the matching traffic - `tres_load_balancer_target_group.<name>.target_group_id`. Left out: the load balancer's default target group.",
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"host": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Domain: an exact name (`api.example.com`) or `*.example.com` for all of its subdomains. Lower case and without a trailing dot; an internationalized domain in its `xn--` form. The only match on a `tcp` listener (TLS SNI).",
				Validators:          []validator.String{ruleHostValidator{}},
			},
			"path": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Path prefix, `http` and `https` listeners only: `/api` matches `/api` and every path under `/api/`; `/api/` matches the paths under `/api/` only. Letters, digits and `. _ ~ % / -`, up to 200 characters. With `host` too, both must match.",
				Validators:          []validator.String{stringvalidator.RegexMatches(lbRulePathRe, "must start with / followed by at least one more character (letters, digits and . _ ~ % / -), up to 200 characters; a rule for / alone would match everything - leave path out and use host, or set the listener's target_group_id")},
			},
			"priority": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: "Order on the listener, lowest first (1-10000). Left out: after the listener's existing rules (the highest priority plus 10).",
				PlanModifiers:       []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
				Validators:          []validator.Int64{int64validator.Between(1, 10000)},
			},
		},
	}
}

func (r *lbRuleResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.AtLeastOneOf(path.MatchRoot("host"), path.MatchRoot("path")),
	}
}

func (r *lbRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *lbRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()

	body := map[string]any{"listener_id": plan.ListenerID.ValueInt64()}
	if known(plan.TargetGroupID) {
		body["target_group_id"] = plan.TargetGroupID.ValueString()
	}
	if known(plan.Host) {
		body["host"] = plan.Host.ValueString()
	}
	if known(plan.Path) {
		body["path"] = plan.Path.ValueString()
	}
	if known(plan.Priority) {
		body["priority"] = plan.Priority.ValueInt64()
	}
	var out lbRuleEnvelope
	if err := r.client.Post(ctx, "/load-balancers/"+lbID+"/rules", body, &out); err != nil {
		resp.Diagnostics.AddError("Rule could not be created", ruleErrorDetail(err))
		return
	}
	plan.ID = types.StringValue(joinID(lbID, out.Rule.ID))
	prior := plan.TargetGroupID
	applyRule(&plan, out.Rule, loadBalancerAPI{})
	if !known(prior) {
		plan.TargetGroupID = types.StringNull() // created without one: the API put it in the default group
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<rule_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, parts[0])
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer rule")
		return
	}
	if rule, ok := findRule(lb, parts[1]); ok {
		state.LoadBalancerID = types.StringValue(parts[0])
		state.RuleID = types.StringValue(rule.ID)
		applyRule(&state, rule, lb)
		resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
		return
	}
	resp.State.RemoveResource(ctx) // deleted outside Terraform (or with its listener)
}

// Update - target_group_id, host, path and priority change in place (PUT /load-balancers/{id}/rules/{rule_id},
// only the changed fields; a null host or path removes it, a null target_group_id selects the default group).
func (r *lbRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state lbRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<rule_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	put := map[string]any{}
	if !plan.TargetGroupID.Equal(state.TargetGroupID) {
		put["target_group_id"] = refIDBody(plan.TargetGroupID)
	}
	if !plan.Host.Equal(state.Host) {
		put["host"] = refIDBody(plan.Host)
	}
	if !plan.Path.Equal(state.Path) {
		put["path"] = refIDBody(plan.Path)
	}
	if known(plan.Priority) && !plan.Priority.Equal(state.Priority) {
		put["priority"] = plan.Priority.ValueInt64()
	}
	if len(put) == 0 {
		resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
		return
	}
	var out lbRuleEnvelope
	if err := r.client.Put(ctx, "/load-balancers/"+parts[0]+"/rules/"+parts[1], put, &out); err != nil {
		resp.Diagnostics.AddError("Rule could not be updated", ruleErrorDetail(err))
		return
	}
	prior := plan.TargetGroupID
	applyRule(&plan, out.Rule, loadBalancerAPI{})
	if !known(prior) {
		plan.TargetGroupID = types.StringNull() // sent as null: the default group
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<rule_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+parts[0]+"/rules/"+parts[1])); err != nil {
		resp.Diagnostics.AddError("Rule could not be deleted", err.Error())
	}
}

func (r *lbRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<load_balancer_id>/<rule_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), parts[0])...)
}

// findRule - a rule of any listener of the load balancer (the API lists them under their listener).
func findRule(lb loadBalancerAPI, id string) (lbRuleAPI, bool) {
	for _, l := range lb.Listeners {
		for _, rule := range l.Rules {
			if strings.EqualFold(rule.ID, id) {
				if rule.ListenerID == 0 {
					rule.ListenerID = l.ID
				}
				return rule, true
			}
		}
	}
	return lbRuleAPI{}, false
}

// applyRule - the API's view of the rule. lb (for the default target group's id) may be empty when the
// caller handles target_group_id itself.
func applyRule(m *lbRuleModel, rule lbRuleAPI, lb loadBalancerAPI) {
	m.RuleID = types.StringValue(rule.ID)
	if rule.ListenerID != 0 {
		m.ListenerID = types.Int64Value(rule.ListenerID)
	}
	m.TargetGroupID = targetGroupRefValue(m.TargetGroupID, rule.TargetGroupID, lb)
	m.Host = stringPtrOrNull(rule.Host)
	m.Path = stringPtrOrNull(rule.Path)
	m.Priority = types.Int64Value(rule.Priority)
}

func stringPtrOrNull(v *string) types.String {
	if v == nil || *v == "" {
		return types.StringNull()
	}
	return types.StringValue(*v)
}

func ruleErrorDetail(err error) string {
	detail := err.Error()
	switch ErrorCode(err) {
	case "invalid_listener":
		detail += "\n\nlistener_id must be a listener of the same load balancer (tres_load_balancer_listener.<name>.listener_id)."
	case "path_not_supported":
		detail += "\n\nOn a tcp listener a rule can only match host (the TLS SNI name); path needs an http or https listener."
	case "invalid_rule":
		detail += "\n\nSet host (and / or path on an http or https listener)."
	case "duplicate_rule":
		detail += "\n\nThe listener already has a rule with the same host and path."
	case "rule_limit_reached":
		detail += "\n\nThe load balancer's plan allows no more rules - choose a larger load_balancer_type (see max_rules of the tres_load_balancer_type data source)."
	case "invalid_target_group":
		detail = targetGroupHint(err)
	}
	return detail
}

// ruleHostValidator - a domain in the form the API stores (see lbRuleHostRe): at least two labels and a
// last label with a letter (not an IP address).
type ruleHostValidator struct{}

func (ruleHostValidator) Description(context.Context) string {
	return "value must be a lower-case domain name such as api.example.com or *.example.com"
}
func (v ruleHostValidator) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (ruleHostValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}
	h := req.ConfigValue.ValueString()
	base := strings.TrimPrefix(h, "*.")
	labels := strings.Split(base, ".")
	if len(h) <= 253 && lbRuleHostRe.MatchString(h) && len(labels) >= 2 && lbHasLetter.MatchString(labels[len(labels)-1]) {
		return
	}
	hint := ""
	switch {
	case strings.ToLower(h) != h:
		hint = " Use lower case: " + strings.ToLower(h)
	case strings.HasSuffix(h, "."):
		hint = " Leave out the trailing dot."
	case strings.Contains(h, "://") || strings.Contains(h, "/") || strings.Contains(h, ":"):
		hint = " Only the domain: no scheme, port or path."
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Invalid domain",
		"\""+h+"\" is not a domain name like api.example.com or *.example.com."+hint)
}

var (
	_ resource.Resource                     = &lbRuleResource{}
	_ resource.ResourceWithImportState      = &lbRuleResource{}
	_ resource.ResourceWithConfigValidators = &lbRuleResource{}
)
