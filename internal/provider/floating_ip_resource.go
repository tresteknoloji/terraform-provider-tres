package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type floatingIPResource struct{ client *Client }

func NewFloatingIPResource() resource.Resource { return &floatingIPResource{} }

type floatingIPModel struct {
	ID           types.String  `tfsdk:"id"`
	Location     types.String  `tfsdk:"location"`
	Server       types.String  `tfsdk:"server"`
	RDNS         types.String  `tfsdk:"rdns"`
	Address      types.String  `tfsdk:"address"`
	Version      types.Int64   `tfsdk:"version"`
	Status       types.String  `tfsdk:"status"`
	MonthlyPrice types.Float64 `tfsdk:"monthly_price"`
}

type floatingIPAPI struct {
	ID           string  `json:"id"`
	Address      string  `json:"address"`
	Version      int64   `json:"version"`
	Status       string  `json:"status"`
	AttachedTo   string  `json:"attached_to"`
	RDNS         string  `json:"rdns"`
	MonthlyPrice float64 `json:"monthly_price"`
}

type floatingIPEnvelope struct {
	FloatingIP floatingIPAPI `json:"floating_ip"`
}

func (r *floatingIPResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_floating_ip"
}

func (r *floatingIPResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "A floating IP. If `server` (uuid) is set, it is attached to that server; changing it reattaches the IP.",
		Attributes: map[string]schema.Attribute{
			"id":            schema.StringAttribute{Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}},
			"location":      schema.StringAttribute{Optional: true, MarkdownDescription: "Region name/slug.", PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()}},
			"server":        schema.StringAttribute{Optional: true, MarkdownDescription: "UUID of the server to attach to."},
			"rdns":          schema.StringAttribute{Optional: true, Computed: true, MarkdownDescription: "Reverse DNS (PTR) hostname."},
			"address":       schema.StringAttribute{Computed: true},
			"version":       schema.Int64Attribute{Computed: true},
			"status":        schema.StringAttribute{Computed: true},
			"monthly_price": schema.Float64Attribute{Computed: true},
		},
	}
}

func (r *floatingIPResource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client, _ = req.ProviderData.(*Client)
}

func (r *floatingIPResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan floatingIPModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	configuredRDNS := plan.RDNS

	body := map[string]any{}
	if !plan.Location.IsNull() {
		body["location"] = plan.Location.ValueString()
	}
	var out floatingIPEnvelope
	if err := r.client.Post("/floating-ips", body, &out); err != nil {
		resp.Diagnostics.AddError("Floating IP oluşturulamadı", err.Error())
		return
	}
	r.apply(&plan, out.FloatingIP)

	if !plan.Server.IsNull() && plan.Server.ValueString() != "" {
		if err := r.assign(plan.ID.ValueString(), plan.Server.ValueString()); err != nil {
			resp.Diagnostics.AddError("Floating IP bağlanamadı", err.Error())
			return
		}
	}
	if !configuredRDNS.IsNull() && configuredRDNS.ValueString() != "" {
		if err := r.setRDNS(plan.ID.ValueString(), configuredRDNS.ValueString()); err != nil {
			resp.Diagnostics.AddError("rDNS ayarlanamadı", err.Error())
			return
		}
		plan.RDNS = configuredRDNS
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *floatingIPResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state floatingIPModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var out floatingIPEnvelope
	if err := r.client.Get("/floating-ips/"+state.ID.ValueString(), &out); err != nil {
		if IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Could not read resource", err.Error())
		return
	}
	r.apply(&state, out.FloatingIP)
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *floatingIPResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan floatingIPModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Server.IsNull() && plan.Server.ValueString() != "" {
		if err := r.assign(plan.ID.ValueString(), plan.Server.ValueString()); err != nil {
			resp.Diagnostics.AddError("Floating IP yeniden bağlanamadı", err.Error())
			return
		}
	}
	if !plan.RDNS.IsNull() {
		if err := r.setRDNS(plan.ID.ValueString(), plan.RDNS.ValueString()); err != nil {
			resp.Diagnostics.AddError("rDNS ayarlanamadı", err.Error())
			return
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

func (r *floatingIPResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state floatingIPModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if err := r.client.Delete("/floating-ips/" + state.ID.ValueString()); err != nil && !IsNotFound(err) {
		resp.Diagnostics.AddError("Floating IP serbest bırakılamadı", err.Error())
	}
}

func (r *floatingIPResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *floatingIPResource) assign(id, serverUUID string) error {
	return r.client.Post("/floating-ips/"+id+"/actions/assign", map[string]any{"server": serverUUID}, nil)
}

func (r *floatingIPResource) setRDNS(id, hostname string) error {
	return r.client.Post("/floating-ips/"+id+"/actions/rdns", map[string]any{"hostname": hostname}, nil)
}

func (r *floatingIPResource) apply(m *floatingIPModel, api floatingIPAPI) {
	m.ID = types.StringValue(api.ID)
	m.Address = types.StringValue(api.Address)
	m.Version = types.Int64Value(api.Version)
	m.Status = types.StringValue(api.Status)
	m.MonthlyPrice = types.Float64Value(api.MonthlyPrice)
	if api.RDNS == "" {
		m.RDNS = types.StringNull()
	} else {
		m.RDNS = types.StringValue(api.RDNS)
	}
}

var (
	_ resource.Resource                = &floatingIPResource{}
	_ resource.ResourceWithImportState = &floatingIPResource{}
)
