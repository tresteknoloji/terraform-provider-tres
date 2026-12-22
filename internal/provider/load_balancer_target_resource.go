package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type loadBalancerTargetResource struct{ client *Client }

func NewLoadBalancerTargetResource() resource.Resource { return &loadBalancerTargetResource{} }

type lbTargetModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	ServerID       types.String `tfsdk:"server_id"`
	IP             types.String `tfsdk:"ip"`
	Port           types.Int64  `tfsdk:"port"`
	Weight         types.Int64  `tfsdk:"weight"`
}

func (r *loadBalancerTargetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_target"
}

func (r *loadBalancerTargetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	repInt := []planmodifier.Int64{int64planmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **backend** of a `tres_load_balancer`: a Tres server (`server_id`) or any IP address (`ip`). Every listener sends traffic to every target. The API has no update endpoint for targets, so changing any argument **replaces the target**.",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<target_id>`.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"load_balancer_id": schema.StringAttribute{Required: true, MarkdownDescription: "Load balancer ID (`tres_load_balancer.id`).", PlanModifiers: repStr},
			"server_id":        schema.StringAttribute{Optional: true, MarkdownDescription: "Server ID (`tres_server.id`). Exactly one of `server_id` or `ip`.", PlanModifiers: repStr},
			"ip":               schema.StringAttribute{Optional: true, MarkdownDescription: "Backend IP address. Exactly one of `server_id` or `ip`.", PlanModifiers: repStr},
			"port":             schema.Int64Attribute{Optional: true, MarkdownDescription: "Backend port; overrides the listener's `target_port` for this target.", PlanModifiers: repInt},
			"weight":           schema.Int64Attribute{Optional: true, Computed: true, Default: int64default.StaticInt64(1), MarkdownDescription: "Weight (1–256, default `1`).", PlanModifiers: repInt},
		},
	}
}

func (r *loadBalancerTargetResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *loadBalancerTargetResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg lbTargetModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.ServerID.IsUnknown() || cfg.IP.IsUnknown() {
		return
	}
	if cfg.ServerID.IsNull() == cfg.IP.IsNull() {
		resp.Diagnostics.AddError("Invalid target", "Set exactly one of `server_id` or `ip`.")
	}
	if !cfg.Port.IsNull() && !cfg.Port.IsUnknown() && (cfg.Port.ValueInt64() < 1 || cfg.Port.ValueInt64() > 65535) {
		resp.Diagnostics.AddAttributeError(path.Root("port"), "Invalid port", "port must be between 1 and 65535.")
	}
	if !cfg.Weight.IsNull() && !cfg.Weight.IsUnknown() && (cfg.Weight.ValueInt64() < 1 || cfg.Weight.ValueInt64() > 256) {
		resp.Diagnostics.AddAttributeError(path.Root("weight"), "Invalid weight", "weight must be between 1 and 256.")
	}
}

func (r *loadBalancerTargetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()
	kind, target := targetOf(plan)

	body := map[string]any{"type": kind, "target": target, "weight": plan.Weight.ValueInt64()}
	if !plan.Port.IsNull() {
		body["port"] = plan.Port.ValueInt64()
	}

	var out loadBalancerEnvelope
	if err := r.client.Post("/load-balancers/"+lbID+"/targets", body, &out); err != nil {
		resp.Diagnostics.AddError("Target could not be added", err.Error())
		return
	}
	lb := out.LoadBalancer
	if lb.ID == "" {
		var err error
		if lb, err = getLoadBalancer(r.client, lbID); err != nil {
			resp.Diagnostics.AddError("Load balancer could not be read after adding the target", err.Error())
			return
		}
	}
	// Yanıt yeni hedefin id'sini ayrıca vermez; tip + hedef + port ile bulunur.
	t, ok := findTarget(lb.Targets, kind, target, plan.Port.ValueInt64(), !plan.Port.IsNull())
	if !ok {
		resp.Diagnostics.AddError("Target not found after create",
			fmt.Sprintf("The API accepted target %s %s but it is missing from load balancer %s.", kind, target, lbID))
		return
	}
	r.apply(&plan, lbID, t)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerTargetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, tid, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid target ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(r.client, lbID)
	if err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}
	for _, t := range lb.Targets {
		if strconv.FormatInt(t.ID, 10) == tid {
			r.apply(&state, lbID, t)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update — bütün argümanlar RequiresReplace; çağrılmaz.
func (r *loadBalancerTargetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lbTargetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerTargetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbTargetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, tid, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid target ID", err.Error())
		return
	}
	if err := r.client.Delete("/load-balancers/" + lbID + "/targets/" + tid); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Target could not be removed", err.Error())
	}
}

func (r *loadBalancerTargetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	lbID, _, err := splitSubID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), lbID)...)
}

func (r *loadBalancerTargetResource) apply(m *lbTargetModel, lbID string, t lbTargetAPI) {
	// Import: state'te yalnız id var (server_id ile ip'den biri her zaman dolu olur).
	imported := m.ServerID.IsNull() && m.IP.IsNull()
	m.ID = types.StringValue(subID(lbID, t.ID))
	m.LoadBalancerID = types.StringValue(lbID)
	if t.Type == "server" {
		m.ServerID = types.StringValue(t.Target)
		m.IP = types.StringNull()
	} else {
		m.IP = types.StringValue(t.Target)
		m.ServerID = types.StringNull()
	}
	// port Optional (computed değil): config'te yoksa null kalır; import'ta API'deki değer alınır.
	if (imported || !m.Port.IsNull()) && t.Port != nil && *t.Port != 0 {
		m.Port = types.Int64Value(*t.Port)
	}
	if t.Weight > 0 {
		m.Weight = types.Int64Value(t.Weight)
	}
}

func targetOf(m lbTargetModel) (string, string) {
	if !m.ServerID.IsNull() && m.ServerID.ValueString() != "" {
		return "server", m.ServerID.ValueString()
	}
	return "ip", m.IP.ValueString()
}

func findTarget(ts []lbTargetAPI, kind, target string, port int64, portSet bool) (lbTargetAPI, bool) {
	var match lbTargetAPI
	found := false
	for _, t := range ts {
		if t.Type == kind && t.Target == target && int64PtrEqual(t.Port, port, portSet) {
			// Aynı hedef birden çok kez eklenebilir; en yeni (en büyük id) bizimkidir.
			if !found || t.ID > match.ID {
				match, found = t, true
			}
		}
	}
	return match, found
}

var (
	_ resource.Resource                   = &loadBalancerTargetResource{}
	_ resource.ResourceWithImportState    = &loadBalancerTargetResource{}
	_ resource.ResourceWithValidateConfig = &loadBalancerTargetResource{}
)
