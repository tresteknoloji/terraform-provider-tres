package provider

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var lbProtocols = []string{"tcp", "http", "https"}

type loadBalancerListenerResource struct{ client *Client }

func NewLoadBalancerListenerResource() resource.Resource { return &loadBalancerListenerResource{} }

type lbListenerModel struct {
	ID             types.String `tfsdk:"id"`
	LoadBalancerID types.String `tfsdk:"load_balancer_id"`
	Protocol       types.String `tfsdk:"protocol"`
	Port           types.Int64  `tfsdk:"port"`
	TargetPort     types.Int64  `tfsdk:"target_port"`
	CertificateID  types.String `tfsdk:"certificate_id"`
	RedirectHTTPS  types.Bool   `tfsdk:"redirect_https"`
	Sticky         types.Bool   `tfsdk:"sticky"`
	HealthCheck    types.String `tfsdk:"health_check"`
}

func (r *loadBalancerListenerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_listener"
}

func (r *loadBalancerListenerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	repStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	repInt := []planmodifier.Int64{int64planmodifier.RequiresReplace()}
	repBool := []planmodifier.Bool{boolplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **listener** (frontend port) on a `tres_load_balancer`. The API has no update endpoint for listeners, so changing any argument **replaces the listener** (a brief interruption on that port).",
		Attributes: map[string]schema.Attribute{
			"id":               schema.StringAttribute{Computed: true, MarkdownDescription: "`<load_balancer_id>/<listener_id>`.", PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"load_balancer_id": schema.StringAttribute{Required: true, MarkdownDescription: "Load balancer ID (`tres_load_balancer.id`).", PlanModifiers: repStr},
			"protocol":         schema.StringAttribute{Required: true, MarkdownDescription: "`tcp`, `http` or `https` (`https` terminates TLS and needs `certificate_id`).", PlanModifiers: repStr},
			"port":             schema.Int64Attribute{Required: true, MarkdownDescription: "Frontend port (1–65535), unique per load balancer.", PlanModifiers: repInt},
			"target_port":      schema.Int64Attribute{Optional: true, MarkdownDescription: "Backend port (defaults to `port`). A `tres_load_balancer_target` with its own `port` overrides it.", PlanModifiers: repInt},
			"certificate_id":   schema.StringAttribute{Optional: true, MarkdownDescription: "Certificate ID (`tres_load_balancer_certificate.certificate_id`); required for `https`.", PlanModifiers: repStr},
			"redirect_https":   schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Redirect plain HTTP to HTTPS (`http` listeners). Default `false`.", PlanModifiers: repBool},
			"sticky":           schema.BoolAttribute{Optional: true, Computed: true, Default: booldefault.StaticBool(false), MarkdownDescription: "Sticky sessions. Default `false`.", PlanModifiers: repBool},
			"health_check":     schema.StringAttribute{Computed: true, MarkdownDescription: "Health check the load balancer runs for this listener, as reported by the API."},
		},
	}
}

func (r *loadBalancerListenerResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *loadBalancerListenerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg lbListenerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfg.Protocol.IsUnknown() && !cfg.Protocol.IsNull() {
		p := cfg.Protocol.ValueString()
		if !oneOf(p, lbProtocols) {
			resp.Diagnostics.AddAttributeError(path.Root("protocol"), "Invalid protocol", fmt.Sprintf("protocol must be one of %v, got %q.", lbProtocols, p))
		}
		if p == "https" && cfg.CertificateID.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "Missing certificate", "An `https` listener needs `certificate_id`.")
		}
	}
	for _, a := range []struct {
		name string
		v    types.Int64
	}{{"port", cfg.Port}, {"target_port", cfg.TargetPort}} {
		if !a.v.IsNull() && !a.v.IsUnknown() && (a.v.ValueInt64() < 1 || a.v.ValueInt64() > 65535) {
			resp.Diagnostics.AddAttributeError(path.Root(a.name), "Invalid port", fmt.Sprintf("%s must be between 1 and 65535.", a.name))
		}
	}
}

func (r *loadBalancerListenerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan lbListenerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID := plan.LoadBalancerID.ValueString()

	body := map[string]any{
		"protocol":       plan.Protocol.ValueString(),
		"port":           plan.Port.ValueInt64(),
		"redirect_https": plan.RedirectHTTPS.ValueBool(),
		"sticky":         plan.Sticky.ValueBool(),
	}
	if !plan.TargetPort.IsNull() {
		body["target_port"] = plan.TargetPort.ValueInt64()
	}
	if !plan.CertificateID.IsNull() && plan.CertificateID.ValueString() != "" {
		body["certificate_id"] = plan.CertificateID.ValueString()
	}

	var out loadBalancerEnvelope
	if err := r.client.Post("/load-balancers/"+lbID+"/listeners", body, &out); err != nil {
		resp.Diagnostics.AddError("Listener could not be created", err.Error())
		return
	}
	lb := out.LoadBalancer
	if lb.ID == "" { // yanıtta LB yoksa tazele
		var err error
		if lb, err = getLoadBalancer(r.client, lbID); err != nil {
			resp.Diagnostics.AddError("Load balancer could not be read after adding the listener", err.Error())
			return
		}
	}
	// Yanıt yeni listener'ın id'sini ayrıca vermez; port LB içinde tekildir.
	l, ok := findListener(lb.Listeners, plan.Protocol.ValueString(), plan.Port.ValueInt64())
	if !ok {
		resp.Diagnostics.AddError("Listener not found after create",
			fmt.Sprintf("The API accepted the %s listener on port %d but it is missing from load balancer %s.", plan.Protocol.ValueString(), plan.Port.ValueInt64(), lbID))
		return
	}
	r.apply(&plan, lbID, l)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerListenerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbListenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, lid, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid listener ID", err.Error())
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
	for _, l := range lb.Listeners {
		if strconv.FormatInt(l.ID, 10) == lid {
			r.apply(&state, lbID, l)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

// Update — bütün argümanlar RequiresReplace; çağrılmaz.
func (r *loadBalancerListenerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lbListenerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *loadBalancerListenerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbListenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lbID, lid, err := splitSubID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid listener ID", err.Error())
		return
	}
	if err := r.client.Delete("/load-balancers/" + lbID + "/listeners/" + lid); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Listener could not be deleted", err.Error())
	}
}

func (r *loadBalancerListenerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	lbID, _, err := splitSubID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), lbID)...)
}

func (r *loadBalancerListenerResource) apply(m *lbListenerModel, lbID string, l lbListenerAPI) {
	imported := m.Protocol.IsNull() // import: state'te yalnız id var
	m.ID = types.StringValue(subID(lbID, l.ID))
	m.LoadBalancerID = types.StringValue(lbID)
	if !strings.EqualFold(m.Protocol.ValueString(), l.Protocol) {
		m.Protocol = types.StringValue(l.Protocol)
	}
	m.Port = types.Int64Value(l.Port)
	// target_port Optional (computed değil): config'te yoksa null kalır; API portu kopyalasa da sahte fark çıkmaz.
	// Import'ta yalnız porttan farklıysa alınır.
	if l.TargetPort != nil && (!m.TargetPort.IsNull() || (imported && *l.TargetPort != l.Port)) {
		m.TargetPort = types.Int64Value(*l.TargetPort)
	}
	m.RedirectHTTPS = types.BoolValue(l.RedirectHTTPS)
	m.Sticky = types.BoolValue(l.Sticky)
	m.HealthCheck = types.StringValue(l.HealthCheck)
	// certificate_id: API sertifika adını (tls_certificate) döndürür, id'yi değil — kullanıcı girdisi korunur.
}

func findListener(ls []lbListenerAPI, protocol string, port int64) (lbListenerAPI, bool) {
	for _, l := range ls {
		if l.Port == port && (protocol == "" || l.Protocol == protocol) {
			return l, true
		}
	}
	return lbListenerAPI{}, false
}

var (
	_ resource.Resource                   = &loadBalancerListenerResource{}
	_ resource.ResourceWithImportState    = &loadBalancerListenerResource{}
	_ resource.ResourceWithValidateConfig = &loadBalancerListenerResource{}
)
