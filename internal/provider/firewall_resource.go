package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type firewallResource struct{ client *Client }

func NewFirewallResource() resource.Resource { return &firewallResource{} }

type firewallModel struct {
	ID              types.String        `tfsdk:"id"`
	Name            types.String        `tfsdk:"name"`
	Description     types.String        `tfsdk:"description"`
	Rules           []firewallRuleModel `tfsdk:"rule"`
	ServerIDs       types.List          `tfsdk:"server_ids"`
	LoadBalancerIDs types.List          `tfsdk:"load_balancer_ids"`
}

type firewallRuleModel struct {
	Action   types.String `tfsdk:"action"`
	Protocol types.String `tfsdk:"protocol"`
	Port     types.String `tfsdk:"port"`
	Source   types.String `tfsdk:"source"`
	Priority types.Int64  `tfsdk:"priority"`
}

type firewallAPI struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Description     string            `json:"description"`
	RuleSet         []firewallRuleAPI `json:"rule_set"`
	ServerIDs       []string          `json:"server_ids"`        // servers the firewall is applied to
	LoadBalancerIDs []string          `json:"load_balancer_ids"` // load balancers the firewall is applied to
}

type firewallRuleAPI struct {
	Action   string `json:"action"`
	Protocol string `json:"protocol"`
	Port     string `json:"port"`
	Source   string `json:"source"`
	Priority int64  `json:"priority"`
}

type firewallEnvelope struct {
	Firewall firewallAPI `json:"firewall"`
}

func (r *firewallResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall"
}

func (r *firewallResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Firewall group - an inbound rule set. Apply it with `firewall_id` on a `tres_server` or a `tres_load_balancer` (or in the panel); one firewall can serve many servers and load balancers, and a rule change applies to all of them. Rules are evaluated by `priority`, lowest first. On a server, **traffic that matches no rule is allowed**: to let through only what the rules allow, end the list with a `deny` rule for protocol `any` from `0.0.0.0/0` at priority `9999` (see the example). On a load balancer the rules only decide who may reach its listener ports, and unmatched traffic is denied - see `tres_load_balancer`.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":        schema.StringAttribute{Required: true},
			"description": schema.StringAttribute{Optional: true},
			"server_ids": schema.ListAttribute{
				Computed: true, ElementType: types.StringType,
				MarkdownDescription: "IDs of the servers the firewall is applied to (however it was applied - `tres_server.firewall_id`, the panel or the API). Refreshed on every read.",
			},
			"load_balancer_ids": schema.ListAttribute{
				Computed: true, ElementType: types.StringType,
				MarkdownDescription: "IDs of the load balancers the firewall is applied to. Refreshed on every read.",
			},
			"rule": schema.ListNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Inbound traffic rules - a list of objects (`rule = [{ ... }, { ... }]`).",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"action": schema.StringAttribute{
							Optional: true, Computed: true, Default: stringdefault.StaticString("allow"),
							MarkdownDescription: "`allow` (default) or `deny`.",
							Validators:          []validator.String{stringvalidator.OneOf("allow", "deny")},
						},
						"protocol": schema.StringAttribute{
							Optional: true, Computed: true, Default: stringdefault.StaticString("tcp"),
							MarkdownDescription: "`tcp` (default), `udp`, `icmp` or `any`.",
							Validators:          []validator.String{stringvalidator.OneOf("tcp", "udp", "icmp", "any")},
						},
						"port": schema.StringAttribute{Optional: true, MarkdownDescription: "Single port (`80`) or a range (`1000-2000`). Required for `tcp` / `udp`; a `tcp` / `udp` rule without a port is ignored."},
						"source": schema.StringAttribute{
							Optional: true, Computed: true, Default: stringdefault.StaticString("0.0.0.0/0"),
							MarkdownDescription: "Source address or CIDR (default `0.0.0.0/0`).",
						},
						"priority": schema.Int64Attribute{
							Optional: true, Computed: true,
							MarkdownDescription: "Evaluation order, 1-9999 - lowest first (default: 10, 20, 30, … by position).",
							Validators:          []validator.Int64{int64validator.Between(1, 9999)},
						},
					},
				},
			},
		},
	}
}

// ValidateConfig - a tcp / udp rule without a port would be dropped by the API (and the applied rule list
// would no longer match the configuration).
func (r *firewallResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var rules types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("rule"), &rules)...)
	if resp.Diagnostics.HasError() || !known(rules) {
		return
	}
	var items []firewallRuleModel
	resp.Diagnostics.Append(rules.ElementsAs(ctx, &items, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for i, rl := range items {
		if rl.Protocol.IsUnknown() || rl.Port.IsUnknown() {
			continue
		}
		proto := "tcp"
		if !rl.Protocol.IsNull() {
			proto = rl.Protocol.ValueString()
		}
		if (proto == "tcp" || proto == "udp") && strings.TrimSpace(rl.Port.ValueString()) == "" {
			resp.Diagnostics.AddAttributeError(path.Root("rule").AtListIndex(i).AtName("port"), "Missing port",
				fmt.Sprintf("A %s rule needs a port (e.g. \"443\" or \"1000-2000\"); use protocol = \"any\" for all traffic.", proto))
		}
	}
}

func (r *firewallResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *firewallResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan firewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.write(ctx, true, "/firewalls", plan)
	if err != nil {
		resp.Diagnostics.AddError("Güvenlik duvarı oluşturulamadı", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(&plan, out.Firewall)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *firewallResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out firewallEnvelope
	if err := r.client.Get(ctx, "/firewalls/"+state.ID.ValueString(), &out); err != nil {
		handleReadError(ctx, resp, err, "Firewall")
		return
	}
	resp.Diagnostics.Append(r.apply(&state, out.Firewall)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *firewallResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan firewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.write(ctx, false, "/firewalls/"+plan.ID.ValueString(), plan)
	if err != nil {
		resp.Diagnostics.AddError("Güvenlik duvarı güncellenemedi", err.Error())
		return
	}
	resp.Diagnostics.Append(r.apply(&plan, out.Firewall)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *firewallResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/firewalls/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Güvenlik duvarı silinemedi", err.Error())
	}
}

func (r *firewallResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *firewallResource) write(ctx context.Context, create bool, endpoint string, plan firewallModel) (firewallEnvelope, error) {
	rules := make([]map[string]any, 0, len(plan.Rules))
	for _, rl := range plan.Rules {
		rule := map[string]any{
			"action":   rl.Action.ValueString(),
			"protocol": rl.Protocol.ValueString(),
			"port":     rl.Port.ValueString(),
			"source":   rl.Source.ValueString(),
		}
		// A rule without a priority is left to the API (10, 20, 30, … by position): sending 0 is rejected.
		if !rl.Priority.IsNull() && !rl.Priority.IsUnknown() {
			rule["priority"] = rl.Priority.ValueInt64()
		}
		rules = append(rules, rule)
	}
	body := map[string]any{"name": plan.Name.ValueString(), "description": plan.Description.ValueString(), "rules": rules}
	var out firewallEnvelope
	if create {
		return out, r.client.Post(ctx, endpoint, body, &out)
	}
	return out, r.client.Put(ctx, endpoint, body, &out)
}

func (r *firewallResource) apply(m *firewallModel, api firewallAPI) diag.Diagnostics {
	m.ID = types.StringValue(api.ID)
	m.Name = types.StringValue(api.Name)
	if api.Description == "" {
		m.Description = types.StringNull()
	} else {
		m.Description = types.StringValue(api.Description)
	}
	rules := make([]firewallRuleModel, 0, len(api.RuleSet))
	for _, rl := range api.RuleSet {
		rules = append(rules, firewallRuleModel{
			Action:   types.StringValue(rl.Action),
			Protocol: types.StringValue(rl.Protocol),
			Port:     stringOrNull(rl.Port), // icmp / any rules have no port
			Source:   types.StringValue(rl.Source),
			Priority: types.Int64Value(rl.Priority),
		})
	}
	m.Rules = keepRuleOrder(m.Rules, rules) // m.Rules: the planned (Create/Update) or prior (Read) rules
	var diags, d diag.Diagnostics
	m.ServerIDs, d = stringListValue(api.ServerIDs)
	diags.Append(d...)
	m.LoadBalancerIDs, d = stringListValue(api.LoadBalancerIDs)
	diags.Append(d...)
	return diags
}

// keepRuleOrder - the API returns the rules sorted by priority, which need not be the order in which the
// configuration lists them. When the API's rules are the same rules as the planned (or prior) ones - the
// same multiset, in any order - the planned order is kept (with the API's values, e.g. the priorities it
// assigned); this also keeps "no rule argument" (null) apart from an empty list. Otherwise - other rules,
// e.g. after a change outside Terraform - the API's list is used as it is, and the difference is drift.
func keepRuleOrder(want, got []firewallRuleModel) []firewallRuleModel {
	if len(want) != len(got) {
		return got
	}
	if len(got) == 0 {
		return want
	}
	out := make([]firewallRuleModel, len(want))
	used := make([]bool, len(got))
	// Rules with a known priority must match exactly; they are matched first, so that the rules whose
	// priority the API assigns (unknown in the plan) cannot take their counterparts.
	for _, autoPriority := range []bool{false, true} {
		for i, w := range want {
			if w.Priority.IsUnknown() != autoPriority {
				continue
			}
			j := 0
			for ; j < len(got); j++ {
				if !used[j] && sameRule(w, got[j]) {
					break
				}
			}
			if j == len(got) {
				return got
			}
			used[j], out[i] = true, got[j]
		}
	}
	return out
}

// sameRule - w (planned / prior) and g (from the API) are the same rule; an unknown planned priority
// (assigned by the API) matches any priority.
func sameRule(w, g firewallRuleModel) bool {
	return w.Action.Equal(g.Action) && w.Protocol.Equal(g.Protocol) && w.Port.Equal(g.Port) && w.Source.Equal(g.Source) &&
		(w.Priority.IsUnknown() || w.Priority.Equal(g.Priority))
}

var (
	_ resource.Resource                   = &firewallResource{}
	_ resource.ResourceWithImportState    = &firewallResource{}
	_ resource.ResourceWithValidateConfig = &firewallResource{}
)
