package provider

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// ---------------------------------------------------------------------------------------------
// Shared load balancer API types (resource, sub-resources and data sources)
// ---------------------------------------------------------------------------------------------

type lbListenerAPI struct {
	ID             int64  `json:"id"`
	Protocol       string `json:"protocol"`
	Port           int64  `json:"port"`
	TargetPort     *int64 `json:"target_port"`
	TLSCertificate string `json:"tls_certificate"`
	RedirectHTTPS  bool   `json:"redirect_https"`
	Sticky         bool   `json:"sticky"`
	HealthCheck    string `json:"health_check"`
	// API 1.22.0: the group that gets the traffic no rule matches, and the listener's rules (lowest
	// priority first). Older APIs report neither: every target serves every listener.
	TargetGroupID string      `json:"target_group_id,omitempty"`
	Rules         []lbRuleAPI `json:"rules,omitempty"`
}

type lbTargetAPI struct {
	ID            int64  `json:"id"`
	Type          string `json:"type"`
	Target        string `json:"target"`
	Port          *int64 `json:"port"`
	Weight        int64  `json:"weight"`
	TargetGroupID string `json:"target_group_id,omitempty"` // API 1.22.0
}

// lbTargetGroupAPI - a target group (API 1.22.0). Every load balancer has a default group: listeners,
// targets and rules created without target_group_id belong to it.
type lbTargetGroupAPI struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	IsDefault    bool    `json:"is_default"`
	Port         *int64  `json:"port"`
	HealthMode   string  `json:"health_mode"`
	HealthPath   *string `json:"health_path"`
	HealthExpect *string `json:"health_expect"`
	Created      string  `json:"created"`
}

// lbRuleAPI - a listener rule (API 1.22.0): traffic for host and / or path goes to target_group_id.
type lbRuleAPI struct {
	ID            string  `json:"id"`
	ListenerID    int64   `json:"listener_id"`
	TargetGroupID string  `json:"target_group_id"`
	Priority      int64   `json:"priority"`
	Host          *string `json:"host"`
	Path          *string `json:"path"`
	Created       string  `json:"created"`
}

type lbCertificateAPI struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Domains   []string `json:"domains"`
	ExpiresAt string   `json:"expires_at"`
}

type loadBalancerAPI struct {
	ID           string             `json:"id"`
	Label        string             `json:"label"`
	Status       string             `json:"status"`
	Algorithm    string             `json:"algorithm"`
	IPv4         string             `json:"ipv4"`
	IPv6         string             `json:"ipv6"`
	Plan         string             `json:"plan"`
	Region       string             `json:"region"`
	MonthlyPrice *float64           `json:"monthly_price"`
	Currency     string             `json:"currency"`
	TrafficTb    *float64           `json:"traffic_tb"`
	ProjectID    *int64             `json:"project_id"`
	FirewallID   *string            `json:"firewall_id"` // null = listener ports open to everyone
	Created      string             `json:"created"`
	Listeners    []lbListenerAPI    `json:"listeners"`
	Targets      []lbTargetAPI      `json:"targets"`
	Certificates []lbCertificateAPI `json:"certificates"`
	TargetGroups []lbTargetGroupAPI `json:"target_groups,omitempty"` // API 1.22.0
}

// defaultTargetGroupID - the id of the load balancer's default target group ("" before API 1.22.0).
func (lb loadBalancerAPI) defaultTargetGroupID() string {
	for _, g := range lb.TargetGroups {
		if g.IsDefault {
			return g.ID
		}
	}
	return ""
}

// targetGroupRefValue - target_group_id of a listener, target or rule in the state. The API names the
// default target group by its id; in the state it stays null while the prior (configured) value is null,
// so a configuration that leaves target_group_id out has no diff. Any other group - also one assigned
// outside Terraform - is reported with its id.
func targetGroupRefValue(prior types.String, apiRef string, lb loadBalancerAPI) types.String {
	if apiRef == "" { // API older than 1.22.0: no target groups
		if known(prior) {
			return prior
		}
		return types.StringNull()
	}
	if !known(prior) && strings.EqualFold(apiRef, lb.defaultTargetGroupID()) {
		return types.StringNull()
	}
	if known(prior) && strings.EqualFold(prior.ValueString(), apiRef) {
		return prior
	}
	return types.StringValue(apiRef)
}

type loadBalancerEnvelope struct {
	LoadBalancer loadBalancerAPI `json:"load_balancer"`
}

type lbTypeAPI struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	MaxConnections int64   `json:"max_connections"`
	ThroughputMbit int64   `json:"throughput_mbit"`
	MaxTargets     int64   `json:"max_targets"`
	VCPU           int64   `json:"vcpu"`
	RAMGb          float64 `json:"ram_gb"`
	TrafficTb      float64 `json:"traffic_tb"`
	MonthlyPrice   float64 `json:"monthly_price"`
	Currency       string  `json:"currency"`
	// API 1.22.0: rules and TLS certificates per load balancer (0 = unlimited; null from older APIs).
	MaxRules        *int64 `json:"max_rules"`
	MaxCertificates *int64 `json:"max_certificates"`
}

type lbTypesResp struct {
	LoadBalancerTypes []lbTypeAPI `json:"load_balancer_types"`
}

func getLoadBalancer(ctx context.Context, c *Client, id string) (loadBalancerAPI, error) {
	var out loadBalancerEnvelope
	if err := c.Get(ctx, "/load-balancers/"+id, &out); err != nil {
		return loadBalancerAPI{}, err
	}
	return out.LoadBalancer, nil
}

// lookupLoadBalancerType - by name (case-insensitive) or numeric id.
func lookupLoadBalancerType(ctx context.Context, c *Client, name string) (lbTypeAPI, error) {
	var out lbTypesResp
	if err := c.Get(ctx, "/load-balancer-types", &out); err != nil {
		return lbTypeAPI{}, fmt.Errorf("could not list load balancer types: %w", err)
	}
	names := make([]string, 0, len(out.LoadBalancerTypes))
	for _, t := range out.LoadBalancerTypes {
		if strings.EqualFold(t.Name, name) || strconv.FormatInt(t.ID, 10) == name {
			return t, nil
		}
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return lbTypeAPI{}, fmt.Errorf("unknown load balancer type %q (available: %s)", name, strings.Join(names, ", "))
}

// lbCreateTimeout - how long Create waits for the load balancer to become active.
var lbCreateTimeout = 20 * time.Minute

// ---------------------------------------------------------------------------------------------
// tres_load_balancer
// ---------------------------------------------------------------------------------------------

type loadBalancerResource struct{ client *Client }

func NewLoadBalancerResource() resource.Resource { return &loadBalancerResource{} }

type loadBalancerModel struct {
	ID           types.String  `tfsdk:"id"`
	Name         types.String  `tfsdk:"name"`
	Type         types.String  `tfsdk:"load_balancer_type"`
	Location     types.String  `tfsdk:"location"`
	Algorithm    types.String  `tfsdk:"algorithm"`
	ProjectID    types.Int64   `tfsdk:"project_id"`
	FirewallID   types.String  `tfsdk:"firewall_id"`
	Status       types.String  `tfsdk:"status"`
	Region       types.String  `tfsdk:"region"`
	IPv4Address  types.String  `tfsdk:"ipv4_address"`
	IPv6Address  types.String  `tfsdk:"ipv6_address"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
	Currency     types.String  `tfsdk:"currency"`
	TrafficTb    types.Float64 `tfsdk:"traffic_tb"`
	Created      types.String  `tfsdk:"created"`
	DefaultGroup types.String  `tfsdk:"default_target_group_id"`
}

func (r *loadBalancerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer"
}

func (r *loadBalancerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **load balancer** - a managed, dual-stack (IPv4 + IPv6) L4/L7 load balancer at a flat monthly price. Add listeners (`tres_load_balancer_listener`), backends (`tres_load_balancer_target`), TLS certificates (`tres_load_balancer_certificate`) and, to send listeners or domains to different backends, target groups (`tres_load_balancer_target_group`) and rules (`tres_load_balancer_rule`) as separate resources. `name` and a configured `firewall_id` are updated **in place**; changing the type, the location (another region) or the algorithm forces a new load balancer (with a new IP address). `terraform apply` waits until it is `active`.\n\n" +
			"**Firewall.** Only the listener ports of a load balancer are ever reachable - every other port is always closed. Without a firewall the listener ports are open to everyone. With a `tres_firewall`, its rules decide who may reach the listeners; they are applied to the listener ports only, in priority order: an `allow` rule for `tcp` opens the listener ports within its `port` (or range) to its `source`, an `allow` rule for `any` opens every listener port to its `source`, `allow` `icmp` permits ping, `udp` rules are ignored (load balancers listen on TCP) and `deny` rules apply as they are. Unlike on a server, traffic that matches no rule is **denied**.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{Computed: true, MarkdownDescription: "Load balancer ID (uuid).", PlanModifiers: keep},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Display name. **Mutable** - renamed in place.",
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 120)},
			},
			"load_balancer_type": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Plan name, e.g. `LB-1` (GET `/load-balancer-types` or the `tres_load_balancer_type` data source). Changing it **forces a new load balancer**.",
				PlanModifiers:       []planmodifier.String{replaceUnlessCaseChange{}},
			},
			"location": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "Region name/slug, e.g. `tr-ist-1` (GET `/locations`). Moving to another region **forces a new load balancer**; another spelling of the same region does not.",
			},
			"algorithm": schema.StringAttribute{
				Optional: true, Computed: true, Default: stringdefault.StaticString("round_robin"),
				MarkdownDescription: "Balancing algorithm: `round_robin` (default), `leastconn` or `source` (client-IP affinity). Changing it **forces a new load balancer**.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{stringvalidator.OneOf("round_robin", "leastconn", "source")},
			},
			"project_id": schema.Int64Attribute{
				Optional: true, Computed: true,
				MarkdownDescription: projectIDDescription,
				PlanModifiers:       projectIDModifiers(),
			},
			"firewall_id": schema.StringAttribute{
				Optional: true, Computed: true,
				MarkdownDescription: "The firewall that decides who may reach the listener ports - see **Firewall** above. Set it to a `tres_firewall` ID (`tres_firewall.<name>.id`) to apply that firewall - at creation, or **in place** later. Set it to `\"\"` to remove the firewall: the listener ports are open to everyone again (one assigned outside Terraform afterwards then shows up as a change). **Left out**, Terraform does not manage the firewall: whatever is applied - e.g. assigned in the panel - stays as it is and is only reported here (`\"\"` = none); a load balancer Terraform creates (or recreates) then starts without one.",
				PlanModifiers:       keep,
			},
			"status":        schema.StringAttribute{Computed: true, MarkdownDescription: "Status (`provisioning`, `active`, `migrating`, `error`, `suspended`)."},
			"region":        schema.StringAttribute{Computed: true, MarkdownDescription: "Region the load balancer runs in (as reported by the API).", PlanModifiers: keep},
			"ipv4_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv4 address - point your DNS here.", PlanModifiers: keep},
			"ipv6_address":  schema.StringAttribute{Computed: true, MarkdownDescription: "Public IPv6 address.", PlanModifiers: keep},
			"monthly_price": schema.Float64Attribute{Computed: true, MarkdownDescription: "Flat monthly price."},
			"currency":      schema.StringAttribute{Computed: true, MarkdownDescription: "Currency."},
			"traffic_tb":    schema.Float64Attribute{Computed: true, MarkdownDescription: "Included traffic (TB per month)."},
			"created":       schema.StringAttribute{Computed: true, MarkdownDescription: "Creation timestamp.", PlanModifiers: keep},
			"default_target_group_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "ID of the load balancer's **default target group**: listeners, targets and rules without `target_group_id` belong to it. It cannot be deleted. Null before version 1.22.0 of the Tres API.",
				PlanModifiers:       keep,
			},
		},
	}
}

func (r *loadBalancerResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *loadBalancerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	lbType, err := lookupLoadBalancerType(ctx, r.client, plan.Type.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("load_balancer_type"), "Invalid load balancer type", err.Error())
		return
	}
	regionID, regionLabel, err := resolveLocation(ctx, r.client, plan.Location.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("location"), "Invalid location", err.Error())
		return
	}

	body := map[string]any{
		"plan_id":      lbType.ID,
		"label":        plan.Name.ValueString(),
		"region_id":    regionID,
		"region_label": regionLabel,
		"algorithm":    plan.Algorithm.ValueString(),
		// Listeners and targets are managed by their own resources. An explicit empty list also stops
		// the API from adding its default http:80 listener, which Terraform would not know about.
		"listeners": []any{},
		"targets":   []any{},
	}
	if known(plan.ProjectID) {
		body["project_id"] = plan.ProjectID.ValueInt64()
	}
	if known(plan.FirewallID) && plan.FirewallID.ValueString() != "" { // "" = no firewall
		body["firewall_id"] = plan.FirewallID.ValueString()
	}

	var out loadBalancerEnvelope
	if err := r.client.Post(ctx, "/load-balancers", body, &out); err != nil {
		resp.Diagnostics.AddError("Load balancer could not be created", err.Error())
		return
	}
	lb := out.LoadBalancer
	r.apply(&plan, lb)
	// Track it before waiting, so a timeout does not orphan a billed load balancer.
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err = waitFor(ctx, lbCreateTimeout, "the load balancer to become active", func() (bool, string, error) {
		cur, err := getLoadBalancer(ctx, r.client, lb.ID)
		if err != nil {
			return false, "", err
		}
		lb = cur
		switch cur.Status {
		case "active":
			return true, cur.Status, nil
		case "error", "terminated", "suspended":
			return false, cur.Status, fmt.Errorf("the load balancer is %s", cur.Status)
		}
		return false, cur.Status, nil
	})
	r.apply(&plan, lb)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	if err != nil {
		resp.Diagnostics.AddError("Load balancer did not become active", err.Error())
	}
}

func (r *loadBalancerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, state.ID.ValueString())
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer")
		return
	}
	if lb.Status == "terminated" {
		resp.State.RemoveResource(ctx)
		return
	}
	r.apply(&state, lb)
	// location: only filled right after an import (from the reported region); otherwise it keeps the
	// configured spelling - ModifyPlan compares it with the region.
	if state.Location.IsNull() && lb.Region != "" {
		state.Location = types.StringValue(lb.Region)
	}
	// Arguments the API reports follow real changes; the type keeps its configured spelling (`lb-1` and
	// `LB-1` name the same plan).
	state.Name = types.StringValue(lb.Label)
	if lb.Plan != "" && (!known(state.Type) || !strings.EqualFold(state.Type.ValueString(), lb.Plan)) {
		state.Type = types.StringValue(lb.Plan)
	}
	if lb.Algorithm != "" {
		state.Algorithm = types.StringValue(lb.Algorithm)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// ModifyPlan - moving to another region forces a new load balancer; another spelling of the same region
// (or adopting the configured spelling after an import) does not.
func (r *loadBalancerResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}
	var plan, state loadBalancerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	planLocationReplace(ctx, r.client, "location", plan.Location, state.Location, state.Region, req.Private, resp)
}

// Update - name and a configured firewall_id change in place (PUT /load-balancers/{id}, only the changed
// fields; an explicit null firewall_id - configured as "" - removes the firewall; left out of the
// configuration it plans the prior value and is not sent). Also in place: another spelling of the same
// type or region, and a project_id adopted into a state that had none (older provider versions). Every
// other argument forces a new load balancer.
func (r *loadBalancerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state loadBalancerModel
	var cfgFirewall types.String
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("firewall_id"), &cfgFirewall)...)
	if resp.Diagnostics.HasError() {
		return
	}
	id := state.ID.ValueString()

	put := map[string]any{}
	if !plan.Name.Equal(state.Name) {
		put["label"] = plan.Name.ValueString()
	}
	if known(plan.FirewallID) && !plan.FirewallID.Equal(state.FirewallID) {
		put["firewall_id"] = refIDBody(plan.FirewallID)
	}

	var lb loadBalancerAPI
	if len(put) > 0 {
		var out loadBalancerEnvelope
		if err := r.client.Put(ctx, "/load-balancers/"+id, put, &out); err != nil {
			title := "Load balancer could not be renamed"
			if _, ok := put["firewall_id"]; ok {
				title = "Load balancer firewall could not be changed"
			}
			resp.Diagnostics.AddError(title, err.Error())
			return
		}
		lb = out.LoadBalancer
	} else {
		var err error
		if lb, err = getLoadBalancer(ctx, r.client, id); err != nil {
			resp.Diagnostics.AddError("Load balancer could not be read", err.Error())
			return
		}
	}
	plannedFirewall := plan.FirewallID
	r.apply(&plan, lb)
	plan.FirewallID = firewallIDAfterUpdate(cfgFirewall, plannedFirewall, plan.FirewallID)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
	resp.Diagnostics.Append(clearImported(ctx, resp.Private)...)
}

func (r *loadBalancerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state loadBalancerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Load balancer could not be deleted", err.Error())
	}
}

func (r *loadBalancerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importStateWithAdoption(ctx, req, resp, path.Root("id"))
}

// apply - computed fields (and firewall_id, "" = none) from the API; name / type / location / algorithm
// stay as configured (Read follows real changes of name, type and algorithm).
func (r *loadBalancerResource) apply(m *loadBalancerModel, lb loadBalancerAPI) {
	m.ID = types.StringValue(lb.ID)
	m.FirewallID = firewallIDValue(m.FirewallID, lb.FirewallID)
	m.Status = types.StringValue(lb.Status)
	m.Region = types.StringValue(lb.Region)
	m.IPv4Address = types.StringValue(lb.IPv4)
	m.IPv6Address = types.StringValue(lb.IPv6)
	m.MonthlyPrice = float64PtrValue(lb.MonthlyPrice)
	m.Currency = types.StringValue(lb.Currency)
	m.TrafficTb = float64PtrValue(lb.TrafficTb)
	m.Created = types.StringValue(lb.Created)
	m.DefaultGroup = stringOrNull(lb.defaultTargetGroupID())
	setProjectID(&m.ProjectID, lb.ProjectID)
}

func float64PtrValue(v *float64) types.Float64 {
	if v == nil {
		return types.Float64Null()
	}
	return types.Float64Value(*v)
}

// replaceUnlessCaseChange - RequiresReplace, except for a change of letter case only (`lb-1` → `LB-1`
// names the same plan; recorded in place).
type replaceUnlessCaseChange struct{}

func (replaceUnlessCaseChange) Description(context.Context) string {
	return "Changing the value forces a new resource (letter case is ignored)."
}
func (m replaceUnlessCaseChange) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}
func (replaceUnlessCaseChange) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	// A null prior value: the API did not report the type (nothing to compare with) - adopt it.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.StateValue.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return
	}
	if known(req.PlanValue) && known(req.StateValue) && strings.EqualFold(req.PlanValue.ValueString(), req.StateValue.ValueString()) {
		return
	}
	resp.RequiresReplace = true
}

var (
	_ resource.Resource                = &loadBalancerResource{}
	_ resource.ResourceWithImportState = &loadBalancerResource{}
	_ resource.ResourceWithModifyPlan  = &loadBalancerResource{}
)
