package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type lbListenerResource struct{ client *Client }

func NewLoadBalancerListenerResource() resource.Resource { return &lbListenerResource{} }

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

func (r *lbListenerResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_load_balancer_listener"
}

func (r *lbListenerResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replStr := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	replInt := []planmodifier.Int64{int64planmodifier.RequiresReplace()}
	replBool := []planmodifier.Bool{boolplanmodifier.RequiresReplace()}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A **listener** on a `tres_load_balancer` — a public port and protocol that forwards to the load balancer's targets. A port can be used by one listener per load balancer. Listeners have no in-place updates: changing any argument replaces the listener (traffic on that port pauses briefly while it is recreated).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`<load_balancer_id>/<listener_id>`.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"load_balancer_id": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "ID of the `tres_load_balancer`.",
				PlanModifiers:       replStr,
			},
			"protocol": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "`tcp`, `http` or `https` (TLS is terminated on the load balancer — needs `certificate_id`).",
				PlanModifiers:       replStr,
				Validators:          []validator.String{stringvalidator.OneOf("tcp", "http", "https")},
			},
			"port": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Public port (1–65535), unique per load balancer.",
				PlanModifiers:       replInt,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
			},
			"target_port": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Port on the targets (defaults to `port`). A target's own `port` takes precedence.",
				PlanModifiers:       replInt,
				Validators:          []validator.Int64{int64validator.Between(1, 65535)},
			},
			"certificate_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "TLS certificate of an `https` listener — `tres_load_balancer_certificate.<name>.certificate_id`. Required for `https`, not allowed otherwise.",
				PlanModifiers:       replStr,
			},
			"redirect_https": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "For an `http` listener: redirect every request to HTTPS (default `false`).",
				PlanModifiers:       replBool,
			},
			"sticky": schema.BoolAttribute{
				Optional: true, Computed: true, Default: booldefault.StaticBool(false),
				MarkdownDescription: "Cookie-based session stickiness for `http` / `https` listeners (default `false`).",
				PlanModifiers:       replBool,
			},
			"health_check": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Health check applied to the targets (description).",
			},
		},
	}
}

func (r *lbListenerResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var cfg lbListenerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || !known(cfg.Protocol) {
		return
	}
	proto := cfg.Protocol.ValueString()
	if proto == "https" && cfg.CertificateID.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "Missing certificate",
			"An https listener terminates TLS on the load balancer — set certificate_id (tres_load_balancer_certificate.<name>.certificate_id).")
	}
	if proto != "https" && known(cfg.CertificateID) {
		resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "Certificate not used",
			"certificate_id only applies to https listeners.")
	}
	if proto != "http" && known(cfg.RedirectHTTPS) && cfg.RedirectHTTPS.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("redirect_https"), "Redirect not available",
			"redirect_https only applies to http listeners.")
	}
	if proto == "tcp" && known(cfg.Sticky) && cfg.Sticky.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("sticky"), "Stickiness not available",
			"Cookie stickiness needs an http or https listener (for tcp use algorithm = \"source\" on the load balancer).")
	}
}

func (r *lbListenerResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *lbListenerResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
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
	if known(plan.TargetPort) {
		body["target_port"] = plan.TargetPort.ValueInt64()
	}
	if known(plan.CertificateID) {
		body["certificate_id"] = plan.CertificateID.ValueString()
	}

	var out loadBalancerEnvelope
	if err := r.client.Post(ctx, "/load-balancers/"+lbID+"/listeners", body, &out); err != nil {
		if ErrorCode(err) == "listener_port_conflict" || IsConflict(err) {
			resp.Diagnostics.AddAttributeError(path.Root("port"), "Port already in use",
				fmt.Sprintf("%s\n\nAnother listener on this load balancer already uses port %d. Remove it, or bring it under Terraform:\n  terraform import <address> %s/<listener_id>\n(the listener IDs are listed by GET /load-balancers/%s or the tres_load_balancer data source).",
					err.Error(), plan.Port.ValueInt64(), lbID, lbID))
			return
		}
		resp.Diagnostics.AddError("Listener could not be created", err.Error())
		return
	}

	// The API answers with the whole load balancer; the new listener is the newest one on that port.
	var found *lbListenerAPI
	for i := range out.LoadBalancer.Listeners {
		l := &out.LoadBalancer.Listeners[i]
		if l.Port == plan.Port.ValueInt64() && l.Protocol == plan.Protocol.ValueString() && (found == nil || l.ID > found.ID) {
			found = l
		}
	}
	if found == nil {
		resp.Diagnostics.AddError("Unexpected API response", "The created listener is missing from the load balancer response.")
		return
	}
	plan.ID = types.StringValue(joinID(lbID, strconv.FormatInt(found.ID, 10)))
	applyListener(&plan, *found)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbListenerResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state lbListenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<listener_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	lb, err := getLoadBalancer(ctx, r.client, parts[0])
	if err != nil {
		handleReadError(ctx, resp, err, "Load balancer listener")
		return
	}
	for _, l := range lb.Listeners {
		if strconv.FormatInt(l.ID, 10) == parts[1] {
			state.LoadBalancerID = types.StringValue(parts[0])
			applyListener(&state, l)
			resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx) // deleted outside Terraform
}

// Update — every argument forces a replacement; nothing is updated in place.
func (r *lbListenerResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan lbListenerModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *lbListenerResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state lbListenerModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	parts, err := splitID(state.ID.ValueString(), 2, "<load_balancer_id>/<listener_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid ID", err.Error())
		return
	}
	if err := ignoreNotFound(r.client.Delete(ctx, "/load-balancers/"+parts[0]+"/listeners/"+parts[1])); err != nil {
		resp.Diagnostics.AddError("Listener could not be deleted", err.Error())
	}
}

func (r *lbListenerResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts, err := splitID(req.ID, 2, "<load_balancer_id>/<listener_id>")
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", "The listener ID is a number (GET /load-balancers/"+parts[0]+" lists them).")
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("load_balancer_id"), parts[0])...)
}

func applyListener(m *lbListenerModel, l lbListenerAPI) {
	m.Protocol = types.StringValue(l.Protocol)
	m.Port = types.Int64Value(l.Port)
	m.TargetPort = int64PtrValue(l.TargetPort)
	m.CertificateID = stringOrNull(l.TLSCertificate)
	m.RedirectHTTPS = types.BoolValue(l.RedirectHTTPS)
	m.Sticky = types.BoolValue(l.Sticky)
	m.HealthCheck = types.StringValue(l.HealthCheck)
}

var (
	_ resource.Resource                   = &lbListenerResource{}
	_ resource.ResourceWithImportState    = &lbListenerResource{}
	_ resource.ResourceWithValidateConfig = &lbListenerResource{}
)
