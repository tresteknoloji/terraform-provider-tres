package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/float64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const lbReadyTimeout = 10 * time.Minute

var lbAlgorithms = []string{"round_robin", "leastconn", "source"}

type loadBalancerResource struct{ client *Client }

func NewLoadBalancerResource() resource.Resource { return &loadBalancerResource{} }

type loadBalancerModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Type         types.String  `tfsdk:"type"`
	Location     types.String  `tfsdk:"location"`
	Algorithm    types.String  `tfsdk:"algorithm"`
	ProjectID    types.Int64   `tfsdk:"project_id"`
	Status       types.String  `tfsdk:"status"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	TrafficTB    types.Float64 `tfsdk:"traffic_tb"`
}

func (r *loadBalancerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer"
}

func (r *loadBalancerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	// LB'nin güncelleme ucu yok: computed alanlar yalnız yeniden oluşturmada değişir, plan'da state'ten taşınır.
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	keepF := []planmodifier.Float64{float64planmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **load balancer**. Add listeners with `tres_load_balancer_listener`, backends with `tres_load_balancer_target` and TLS certificates with `tres_load_balancer_certificate`. The API has no update endpoint for the load balancer itself, so changing any argument **forces a new load balancer** (and a new IP address).",
		Attributes: map[string]schema.Attribute{
			"id":         schema.StringAttribute{Computed: true, MarkdownDescription: "Load balancer ID (uuid).", PlanModifiers: keep},
			"name":       schema.StringAttribute{Optional: true, MarkdownDescription: "Label. Changing it **forces a new load balancer**.", PlanModifiers: repStr},
			"type":       schema.StringAttribute{Required: true, MarkdownDescription: "Plan name (case-insensitive, e.g. `LB-1`, GET `/load-balancer-types`; see the `tres_load_balancer_type` data source). Changing it **forces a new load balancer**.", PlanModifiers: []planmodifier.String{caseInsensitive{}, stringplanmodifier.RequiresReplace()}},
			"location":   schema.StringAttribute{Required: true, MarkdownDescription: "Region name/slug (e.g. `tr-ist-1`, GET `/locations`). Changing it **forces a new load balancer**.", PlanModifiers: repStr},
			"algorithm":  schema.StringAttribute{Optional: true, Computed: true, Default: stringdefault.StaticString("round_robin"), MarkdownDescription: "Balancing algorithm: `round_robin` (default), `leastconn` or `source`. Changing it **forces a new load balancer**.", PlanModifiers: repStr},
			"project_id": schema.Int64Attribute{Optional: true, MarkdownDescription: "Project id. Changing it **forces a new load balancer**.", PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()}},

			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status at the last refresh.", PlanModifiers: keep},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv4 address.", PlanModifiers: keep},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv6 address (empty if none).", PlanModifiers: keep},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Estimated monthly price.", PlanModifiers: keepF},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency.", PlanModifiers: keep},
			"traffic_tb":    schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic in TB.", PlanModifiers: keepF},
		},
	}
}

func (r *loadBalancerResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *loadBalancerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg loadBalancerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.Algorithm.IsNull() || cfg.Algorithm.IsUnknown() {
		return
	}
	if !oneOf(cfg.Algorithm.ValueString(), lbAlgorithms) {
		resp.Diagnostics.AddAttributeError(path.Root("algorithm"), "Invalid algorithm",
			fmt.Sprintf("algorithm must be one of %v, got %q.", lbAlgorithms, cfg.Algorithm.ValueString()))
	}
}

func (r *loadBalancerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	lbType, err := findLBType(r.client, plan.Type.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("type"), "Unknown load balancer type", err.Error())
		return
	}
	regionID, err := findRegionID(r.client, plan.Location.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("location"), "Unknown location", err.Error())
		return
	}

	body := map[string]any{
		"plan_id":   lbType.ID,
		"region_id": regionID,
		"algorithm": plan.Algorithm.ValueString(),
	}
	if !plan.Name.IsNull() && plan.Name.ValueString() != "" {
		body["label"] = plan.Name.ValueString()
	}
	if !plan.ProjectID.IsNull() {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}

	var out loadBalancerEnvelope
	if err := r.client.Post("/load-balancers", body, &out); err != nil {
		resp.Diagnostics.AddError("Load balancer could not be created", err.Error())
		return
	}
	id := out.LoadBalancer.ID
	// ID'yi hemen state'e yaz: bekleme başarısız olsa bile kaynak kaybolmaz (taint → yeniden oluşturulur).
	plan.ID = types.StringValue(id)
	r.apply(&plan, out.LoadBalancer)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)

	lb, err := waitForLoadBalancerReady(ctx, r.client, id, lbReadyTimeout)
	if err != nil {
		resp.Diagnostics.AddError("Load balancer did not become ready", err.Error())
		return
	}
	r.apply(&plan, lb)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := getLoadBalancer(r.client, state.ID.ValueString())
	if err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}
	// Import: state'te yalnız id var. name/type kullanıcı girdisi olduğundan yalnız import'ta API'den
	// doldurulur; aksi halde API'nin atadığı etiket config'te olmayan bir farka (→ yeniden oluşturma) yol açar.
	imported := state.Type.IsNull()
	r.apply(&state, lb)
	if imported {
		state.Type = types.StringValue(lb.Plan)
		if lb.Label != "" {
			state.Name = types.StringValue(lb.Label)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// Update — bütün argümanlar RequiresReplace; yalnız computed alanlar tazelenir.
func (r *loadBalancerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := getLoadBalancer(r.client, plan.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
		return
	}
	r.apply(&plan, lb)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/load-balancers/" + state.ID.ValueString()); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Load balancer could not be deleted", err.Error())
	}
}

func (r *loadBalancerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *loadBalancerResource) apply(m *loadBalancerModel, lb loadBalancerAPI) {
	m.ID = types.StringValue(lb.ID)
	m.Status = types.StringValue(lb.Status)
	m.IPv4Address = types.StringValue(lb.IPv4)
	m.IPv6Address = types.StringValue(lb.IPv6)
	m.MonthlyPrice = types.Float64Value(lb.MonthlyPrice)
	m.Currency = types.StringValue(lb.Currency)
	m.TrafficTB = types.Float64Value(lb.TrafficTB)
	if lb.Algorithm != "" {
		m.Algorithm = types.StringValue(lb.Algorithm)
	}
	// name/type/location/project_id = kullanıcı girdisi (RequiresReplace) — API görünen değerleriyle ezilmez.
}

// waitForLoadBalancerReady — LB kurulum durumundan çıkıp IPv4 alana kadar bekler.
func waitForLoadBalancerReady(ctx context.Context, c *Client, id string, timeout time.Duration) (loadBalancerAPI, error) {
	deadline := time.Now().Add(timeout)
	for {
		lb, err := getLoadBalancer(c, id)
		if err != nil {
			return lb, err
		}
		switch lb.Status {
		case "error", "failed":
			return lb, fmt.Errorf("load balancer %s is %q (%s)", id, lb.Status, lb.StatusLabel)
		case "pending", "provisioning", "creating", "building", "deploying":
		case "active", "running", "ready", "online":
			return lb, nil
		default:
			if lb.IPv4 != "" { // bilinmeyen durum adı: IP geldiyse hazır say
				return lb, nil
			}
		}
		if time.Now().After(deadline) {
			return lb, fmt.Errorf("load balancer %s is still %q without an IPv4 address after %s", id, lb.Status, timeout)
		}
		select {
		case <-ctx.Done():
			return lb, ctx.Err()
		case <-time.After(c.PollInterval):
		}
	}
}

// caseInsensitive — yalnız büyük/küçük harf farkı olan değişikliği yok sayar (`lb-1` = `LB-1`).
// RequiresReplace'ten önce çalışmalı.
type caseInsensitive struct{}

func (caseInsensitive) Description(context.Context) string {
	return "Ignores changes that differ only in letter case."
}

func (m caseInsensitive) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (caseInsensitive) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.PlanValue.IsUnknown() || req.PlanValue.IsNull() {
		return
	}
	if strings.EqualFold(req.StateValue.ValueString(), req.PlanValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}

func oneOf(v string, allowed []string) bool {
	for _, a := range allowed {
		if v == a {
			return true
		}
	}
	return false
}

var (
	_ resource.Resource                   = &loadBalancerResource{}
	_ resource.ResourceWithImportState    = &loadBalancerResource{}
	_ resource.ResourceWithValidateConfig = &loadBalancerResource{}
)
