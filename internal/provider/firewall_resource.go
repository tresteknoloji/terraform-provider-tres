package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type firewallResource struct{ client *Client }

func NewFirewallResource() resource.Resource { return &firewallResource{} }

type firewallModel struct {
	ID          types.String        `tfsdk:"id"`
	Name        types.String        `tfsdk:"name"`
	Description types.String        `tfsdk:"description"`
	Rules       []firewallRuleModel `tfsdk:"rule"`
}

type firewallRuleModel struct {
	Action   types.String `tfsdk:"action"`
	Protocol types.String `tfsdk:"protocol"`
	Port     types.String `tfsdk:"port"`
	Source   types.String `tfsdk:"source"`
	Priority types.Int64  `tfsdk:"priority"`
}

type firewallAPI struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	RuleSet     []firewallRuleAPI `json:"rule_set"`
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
		MarkdownDescription: "Firewall group (inbound traffic rule set). Assigned to servers via `tres_server`.",
		Attributes: map[string]schema.Attribute{
			"id":          schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"name":        schema.StringAttribute{Required: true},
			"description": schema.StringAttribute{Optional: true},
			"rule": schema.ListNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Inbound traffic rules.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"action":   schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("allow")},
						"protocol": schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("tcp")},
						"port":     schema.StringAttribute{Optional: true, MarkdownDescription: "Single port (`80`) or a range (`1000-2000`)."},
						"source":   schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("0.0.0.0/0")},
						"priority": schema.Int64Attribute{Optional: true, Computed: true},
					},
				},
			},
		},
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
	out, err := r.write(true, "/firewalls", plan)
	if err != nil {
		resp.Diagnostics.AddError("Güvenlik duvarı oluşturulamadı", err.Error())
		return
	}
	r.apply(&plan, out.Firewall)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *firewallResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out firewallEnvelope
	if err := r.client.Get("/firewalls/"+state.ID.ValueString(), &out); err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read resource", err.Error())
		return
	}
	r.apply(&state, out.Firewall)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *firewallResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan firewallModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	out, err := r.write(false, "/firewalls/"+plan.ID.ValueString(), plan)
	if err != nil {
		resp.Diagnostics.AddError("Güvenlik duvarı güncellenemedi", err.Error())
		return
	}
	r.apply(&plan, out.Firewall)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *firewallResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state firewallModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/firewalls/" + state.ID.ValueString()); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Güvenlik duvarı silinemedi", err.Error())
	}
}

func (r *firewallResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *firewallResource) write(create bool, endpoint string, plan firewallModel) (firewallEnvelope, error) {
	rules := make([]map[string]any, 0, len(plan.Rules))
	for _, rl := range plan.Rules {
		rules = append(rules, map[string]any{
			"action":   rl.Action.ValueString(),
			"protocol": rl.Protocol.ValueString(),
			"port":     rl.Port.ValueString(),
			"source":   rl.Source.ValueString(),
			"priority": rl.Priority.ValueInt64(),
		})
	}
	body := map[string]any{"name": plan.Name.ValueString(), "description": plan.Description.ValueString(), "rules": rules}
	var out firewallEnvelope
	if create {
		return out, r.client.Post(endpoint, body, &out)
	}
	return out, r.client.Put(endpoint, body, &out)
}

func (r *firewallResource) apply(m *firewallModel, api firewallAPI) {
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
			Port:     types.StringValue(rl.Port),
			Source:   types.StringValue(rl.Source),
			Priority: types.Int64Value(rl.Priority),
		})
	}
	m.Rules = rules
}

var (
	_ resource.Resource                = &firewallResource{}
	_ resource.ResourceWithImportState = &firewallResource{}
)
